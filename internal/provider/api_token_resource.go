package provider

import (
	"context"
	"fmt"
	"regexp"
	"time"

	unleash "github.com/Unleash/unleash-server-api-go/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Ensure the implementation satisfies the expected interfaces.
var (
	_ resource.Resource              = &apiTokenResource{}
	_ resource.ResourceWithConfigure = &apiTokenResource{}
)

// NewApiTokenResource is a helper function to simplify the provider implementation.
func NewApiTokenResource() resource.Resource {
	return &apiTokenResource{}
}

// apiTokenResource is the data source implementation.
type apiTokenResource struct {
	client *unleash.APIClient
}

type apiTokenResourceModel struct {
	Secret types.String `tfsdk:"secret"`
	// A unique name for this particular token
	TokenName types.String `tfsdk:"token_name"`
	// The type of API token
	Type types.String `tfsdk:"type"`
	// The environment the token has access to. `*` if it has access to all environments.
	Environment types.String `tfsdk:"environment"`
	// The project this token belongs to. Deprecated: use Projects instead.
	Project types.String `tfsdk:"project" deprecated:"true"`
	// The list of projects this token has access to. If the token has access to specific projects they will be listed here. If the token has access to all projects it will be represented as `[*]`
	Projects types.Set `tfsdk:"projects"`
	// The token's expiration date. NULL if the token doesn't have an expiration set.
	ExpiresAt types.String `tfsdk:"expires_at"`
	// If the token is secure. If true, the secret will never be listed
	Secure types.Bool `tfsdk:"secure"`
	// Identifier, used when token is secure.
	Identifier types.String `tfsdk:"identifier"`
}

func (m apiTokenResourceModel) GetTokenIdentifier() string {
	if m.Secure.ValueBool() {
		return m.Identifier.ValueString()
	}
	return m.Secret.ValueString()
}

// Configure adds the provider configured client to the data source.
func (r *apiTokenResource) Configure(ctx context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*unleash.APIClient)
	if !ok {
		tflog.Error(ctx, "Unable to prepare client")
		return
	}
	r.client = client
}

// Metadata returns the data source type name.
func (r *apiTokenResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_token"
}

// Schema defines the schema for the data source. TODO: can we transform OpenAPI schema into TF schema?
func (r *apiTokenResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "ApiToken schema",
		Attributes: map[string]schema.Attribute{
			"secret": schema.StringAttribute{
				Description: "Secret token value.",
				Computed:    true,
				Sensitive:   true,
			},
			"token_name": schema.StringAttribute{
				Description: "The name of the token. Changing this value replaces the token and creates a new secret. Deleting the old token revokes its secret; consumers must use the new secret.",
				Optional:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(warnTokenNameReplacement,
						"Changing the token name replaces the token and revokes the old secret when the old token is deleted.",
						"Changing the token name replaces the token and revokes the old secret when the old token is deleted."),
				},
			},
			"type": schema.StringAttribute{
				Description: "The type of the token.",
				Optional:    true,
			},
			"environment": schema.StringAttribute{
				Description: "An environment the token has access to.",
				Optional:    true,
				Computed:    true,
			},
			"project": schema.StringAttribute{
				Description:        "A project the token belongs to.",
				Optional:           true,
				Computed:           true,
				DeprecationMessage: "Don't use. Use projects instead. This attribute will not work against Unleash v7",
			},
			"projects": schema.SetAttribute{
				Description: "The list of projects this token has access to. If the token has access to specific projects they will be listed here. If the token has access to all projects it will be represented as `[*]`.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
			},
			"expires_at": schema.StringAttribute{
				Description: "When the token expires",
				Optional:    true,
			},
			"secure": schema.BoolAttribute{
				Description: "If true the token uses the new v2 format and the full secret will never be returned after the creation call",
				Optional:    true,
				Computed:    true,
			},
			"identifier": schema.StringAttribute{
				Description: "Set if the token uses the new v2 format, used where v1 would use Secret",
				Optional:    true,
				Computed:    true,
			},
		},
	}
}

func (r *apiTokenResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	tflog.Debug(ctx, "Preparing to create api token resource")
	var plan apiTokenResourceModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Generate API request body from plan
	createAPITokenRequest := unleash.NewCreateApiTokenSchemaOneOf(plan.Type.ValueString(), plan.TokenName.ValueString())
	if !plan.Environment.IsNull() && !plan.Environment.IsUnknown() {
		createAPITokenRequest.SetEnvironment(plan.Environment.ValueString())
	}
	project := plan.Project.ValueString()
	if project != "" {
		createAPITokenRequest.SetProject(project)
	}
	if !plan.Projects.IsNull() && !plan.Projects.IsUnknown() {
		var projects []string
		plan.Projects.ElementsAs(ctx, &projects, false)
		tflog.Debug(ctx, fmt.Sprintf("Iterating over projects: %+v", projects))
		createAPITokenRequest.SetProjects(projects)
	}
	if !plan.ExpiresAt.IsNull() && !plan.ExpiresAt.IsUnknown() {
		expire, err := time.Parse(time.RFC3339, plan.ExpiresAt.ValueString())
		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to parse expiration date",
				err.Error(),
			)
			return
		}
		createAPITokenRequest.SetExpiresAt(expire)
	}

	createAPITokenSchema := unleash.CreateApiTokenSchemaOneOfAsCreateApiTokenSchema(createAPITokenRequest)
	token, api_response, err := r.client.APITokensAPI.CreateApiToken(ctx).CreateApiTokenSchema(createAPITokenSchema).Execute()
	if !ValidateApiResponse(api_response, 201, &resp.Diagnostics, err) {
		return
	}

	// Update model with response
	secret := token.GetSecret()
	if secret == "" {
		resp.Diagnostics.AddError("Missing API token secret", "Unleash created the token but did not return its secret. Check for an existing token before retrying.")
		return
	}
	var newState apiTokenResourceModel
	newState.Secret = types.StringValue(secret)
	newState.TokenName = types.StringValue(token.TokenName)
	newState.Type = types.StringValue(token.Type)
	identifier, found := extractIdentifier(secret)
	if found {
		newState.Secure = types.BoolValue(true)
		newState.Identifier = types.StringValue(identifier)
	} else {
		newState.Secure = types.BoolValue(false)
		newState.Identifier = types.StringNull()
	}
	if token.Environment != nil {
		newState.Environment = types.StringValue(*token.Environment)
	} else {
		newState.Environment = types.StringNull()
	}
	if token.ExpiresAt.IsSet() && token.ExpiresAt.Get() != nil {
		newState.ExpiresAt = types.StringValue(token.ExpiresAt.Get().Format(time.RFC3339))
	} else {
		newState.ExpiresAt = types.StringNull()
	}
	if token.Project != nil {
		newState.Project = types.StringValue(*token.Project)
	} else {
		newState.Project = types.StringNull()
	}
	if token.Projects != nil {
		newState.Projects, _ = basetypes.NewSetValueFrom(ctx, types.StringType, token.Projects)
	} else {
		newState.Projects = types.SetNull(types.StringType)
	}

	// Set state
	if resp.Diagnostics.HasError() {
		fmt.Printf("Before set state: %+v\n", newState)
		tflog.Debug(ctx, fmt.Sprintf("Before set state: %+v", newState))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &newState)...)
	if resp.Diagnostics.HasError() {
		tflog.Debug(ctx, "After set state")
		return
	}
	tflog.Debug(ctx, "Finished creating api token data source", map[string]any{"success": true})
}

func (r *apiTokenResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	tflog.Debug(ctx, "Preparing to read api token resource")
	var state apiTokenResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	tokens, api_response, err := r.client.APITokensAPI.GetAllApiTokens(ctx).Execute()

	if !ValidateApiResponse(api_response, 200, &resp.Diagnostics, err) {
		return
	}

	var token *unleash.ApiTokenSchema
	for _, t := range tokens.Tokens {
		// When v2 tokens are returned from the /api/admin/api-tokens endpoint, the secret field only contains the identifier.
		// Our state has saved the identifier to the Identifier property. Our state secret field still contains the full token, so terraform can pass this on
		secret := t.GetSecret()
		if secret == "" {
			continue
		}
		if secret == state.Identifier.ValueString() {
			token = &t
			state.Secure = types.BoolValue(true)
			break
		} else if secret == state.Secret.ValueString() {
			token = &t
			state.Secure = types.BoolValue(false)
			break
		}
	}

	if token == nil {
		tflog.Warn(ctx, "API token not found, removing from state")
		resp.State.RemoveResource(ctx)
		return
	}

	// Update model with response
	// If we're a v2 token, we can't overwrite the state secret, because the response no longer contains the full secret
	// so we can't acquire tokens into our state if using v2, they must be created by Terraform if we want to control them

	if state.Secure.ValueBool() {
		state.Identifier = types.StringValue(token.GetSecret())
	} else {
		state.Secret = types.StringValue(token.GetSecret())
		state.Identifier = types.StringNull()
	}
	if token.Environment != nil {
		state.Environment = types.StringValue(*token.Environment)
	} else {
		state.Environment = types.StringNull()
	}
	state.TokenName = types.StringValue(token.TokenName)
	state.Type = types.StringValue(token.Type)
	if token.Project != nil {
		state.Project = types.StringValue(*token.Project)
	} else {
		state.Project = types.StringNull()
	}
	if token.Projects != nil {
		state.Projects, _ = basetypes.NewSetValueFrom(ctx, types.StringType, token.Projects)
	} else {
		state.Projects = types.SetNull(types.StringType)
	}
	if token.ExpiresAt.IsSet() && token.ExpiresAt.Get() != nil {
		state.ExpiresAt = types.StringValue(token.ExpiresAt.Get().Format(time.RFC3339))
	} else {
		state.ExpiresAt = types.StringNull()
	}
	tflog.Debug(ctx, "Finished populating model", map[string]any{"success": true})

	// Set state
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	tflog.Debug(ctx, "Finished reading api token data source", map[string]any{"success": true})
}

func (r *apiTokenResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	tflog.Debug(ctx, "Preparing to update api token resource")
	var state apiTokenResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &state)...)

	var expire time.Time
	var err error
	if !state.ExpiresAt.IsNull() && !state.ExpiresAt.IsUnknown() {
		expire, err = time.Parse(time.RFC3339, state.ExpiresAt.ValueString())
		if err != nil {
			resp.Diagnostics.AddError(
				"Unable to parse expiration date",
				err.Error(),
			)
			return
		}
	} else {
		resp.Diagnostics.AddError("ExpiresAt is mandatory when updating a token", "The value provided was null or unknown")
	}
	if resp.Diagnostics.HasError() {
		return
	}
	updateApiTokenSchema := *unleash.NewUpdateApiTokenSchema(expire)

	req.State.Get(ctx, &state) // the id is part of the state, not the plan, this is how we get its value

	api_response, err := r.client.APITokensAPI.UpdateApiToken(ctx, state.GetTokenIdentifier()).UpdateApiTokenSchema(updateApiTokenSchema).Execute()
	if !ValidateApiResponse(api_response, 200, &resp.Diagnostics, err) {
		return
	}

	// Set state
	state.ExpiresAt = types.StringValue(expire.Format(time.RFC3339))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	tflog.Debug(ctx, "Finished updating api token data source", map[string]any{"success": true})
}

func (r *apiTokenResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	tflog.Debug(ctx, "Preparing to delete api token")
	var state apiTokenResourceModel
	diags := req.State.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)

	if resp.Diagnostics.HasError() {
		return
	}
	apiResponse, err := r.client.APITokensAPI.DeleteApiToken(ctx, state.GetTokenIdentifier()).Execute()
	if !ValidateApiResponse(apiResponse, 200, &resp.Diagnostics, err) {
		return
	}

	resp.State.RemoveResource(ctx)
	tflog.Debug(ctx, "Deleted item resource", map[string]any{"success": true})
}

func warnTokenNameReplacement(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = true
	resp.Diagnostics.AddAttributeWarning(req.Path, "Token replacement revokes the old secret",
		"Changing token_name will replace this token. Deleting the old token revokes its secret. Consumers must be updated to use the new token secret.")
}

var tokenPattern = regexp.MustCompile(
	`\.v2_([A-Za-z0-9_-]{22})_([A-Za-z0-9_-]{43})$`,
)

func extractIdentifier(secret string) (string, bool) {
	matches := tokenPattern.FindStringSubmatch(secret)
	if len(matches) != 3 {
		return "", false
	}

	return matches[1], true
}
