package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	unleash "github.com/Unleash/unleash-server-api-go/client"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestAPITokenLifecycle(t *testing.T) {
	const selector = "abcdefghijklmnopqrstuv"
	for _, tc := range []struct {
		name, secret, identifier string
		secure                   bool
	}{
		{"v1", "legacy.secret", "legacy.secret", false},
		{"v2", "test:dev.v2_" + selector + "_" + strings.Repeat("x", 43), selector, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			const path = "/api/admin/api-tokens"
			const token = `{"tokenName":"test","type":"client","projects":["*"],"createdAt":"2026-01-01T00:00:00Z","secure":%t,"secret":%q}`
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST " + path:
					w.WriteHeader(http.StatusCreated)
					fmt.Fprintf(w, token, tc.secure, tc.secret)
				case "GET " + path:
					fmt.Fprintf(w, `{"tokens":[`+token+`]}`, tc.secure, tc.identifier)
				case "PUT " + path + "/" + tc.identifier, "DELETE " + path + "/" + tc.identifier:
					w.WriteHeader(http.StatusOK)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			cfg := unleash.NewConfiguration()
			cfg.Servers[0].URL = server.URL
			r := apiTokenResource{client: unleash.NewAPIClient(cfg)}
			var schema resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &schema)
			plan := tfsdk.Plan{Schema: schema.Schema}
			model := apiTokenResourceModel{
				TokenName: types.StringValue("test"),
				Type:      types.StringValue("client"),
				Projects:  types.SetNull(types.StringType),
			}
			if diags := plan.Set(ctx, &model); diags.HasError() {
				t.Fatal(diags)
			}
			create := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
			r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
			if create.Diagnostics.HasError() {
				t.Fatal(create.Diagnostics)
			}
			read := resource.ReadResponse{State: create.State}
			r.Read(ctx, resource.ReadRequest{State: create.State}, &read)
			if read.Diagnostics.HasError() || read.State.Raw.IsNull() {
				t.Fatalf("refresh failed: %v", read.Diagnostics)
			}
			model.ExpiresAt = types.StringValue("2030-01-01T00:00:00Z")
			if diags := plan.Set(ctx, &model); diags.HasError() {
				t.Fatal(diags)
			}
			update := resource.UpdateResponse{State: read.State}
			r.Update(ctx, resource.UpdateRequest{State: read.State, Plan: plan}, &update)
			if update.Diagnostics.HasError() {
				t.Fatal(update.Diagnostics)
			}
			var saved apiTokenResourceModel
			if diags := update.State.Get(ctx, &saved); diags.HasError() {
				t.Fatal(diags)
			}
			if saved.Secret.ValueString() != tc.secret || saved.Secure.ValueBool() != tc.secure || saved.GetTokenIdentifier() != tc.identifier {
				t.Fatal("token credential or identifier changed")
			}
			del := resource.DeleteResponse{State: update.State}
			r.Delete(ctx, resource.DeleteRequest{State: update.State}, &del)
			if del.Diagnostics.HasError() || !del.State.Raw.IsNull() {
				t.Fatalf("delete failed: %v", del.Diagnostics)
			}
		})
	}
}
