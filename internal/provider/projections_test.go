package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	unleash "github.com/Unleash/unleash-server-api-go/client"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
)

func projectionTestClient(t *testing.T, handler http.HandlerFunc) *unleash.APIClient {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	cfg := unleash.NewConfiguration()
	cfg.Servers[0].URL = server.URL
	return unleash.NewAPIClient(cfg)
}

func TestGroupNameLookupProjectsOnlyList(t *testing.T) {
	client := projectionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/admin/groups":
			if r.URL.Query().Get("projections") != "-users,-projects" {
				t.Errorf("unexpected group list query %s", r.URL)
			}
			fmt.Fprint(w, `{"groups":[{"id":7,"name":"team"}]}`)
		case "/api/admin/groups/7":
			if r.URL.RawQuery != "" {
				t.Errorf("expected full group details, got %s", r.URL)
			}
			fmt.Fprint(w, `{"id":7,"name":"team","description":"full details","users":[],"projects":[]}`)
		default:
			http.NotFound(w, r)
		}
	})
	d := groupDataSource{client: client}
	var resp datasource.ReadResponse
	group, ok := d.fetchGroupByName(t.Context(), "team", &resp)
	if !ok || group.GetDescription() != "full details" {
		t.Fatalf("expected full group details, got %v, diagnostics %v", group, resp.Diagnostics)
	}
}

func TestProjectListRetainsMode(t *testing.T) {
	client := projectionTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Has("view") || query.Get("projections") != "-favorites,-health,-features,-members,-owners,-onboarding,-cleanup,-usage,-activity" {
			t.Errorf("unexpected project list query %s", r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"version":1,"projects":[{"id":"test","name":"Test","description":null,"mode":"private"}]}`)
	})
	projects, _, err := projectListRequest(t.Context(), client).Execute()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects.Projects) != 1 || projects.Projects[0].GetMode() != "private" {
		t.Fatalf("expected a private project, got %v", projects)
	}
}
