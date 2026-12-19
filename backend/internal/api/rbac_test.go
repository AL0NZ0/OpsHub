package api

import (
	"testing"

	"opshub/internal/store"
)

func TestPermissionCatalogUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range permissionCatalog {
		if seen[p.Key] {
			t.Fatalf("duplicate permission key: %s", p.Key)
		}
		seen[p.Key] = true
		if p.Label == "" || p.Group == "" || p.GroupLabel == "" {
			t.Fatalf("incomplete permission definition: %+v", p)
		}
	}
	for k, implied := range permImplies {
		if !seen[k] {
			t.Fatalf("implies source not in catalog: %s", k)
		}
		for _, i := range implied {
			if !seen[i] {
				t.Fatalf("implies target not in catalog: %s", i)
			}
		}
	}
}

func TestBuildPrincipalWildcardAndImplication(t *testing.T) {
	admin := buildPrincipal(&store.UserAccess{
		User: store.User{ID: "u1", Username: "admin", RoleID: "r1", RoleName: "admin"},
		Role: store.Role{ID: "r1", Name: "admin", Builtin: true, Permissions: []string{"*"}, ClusterScope: "all"},
	})
	for _, p := range permissionCatalog {
		if !admin.Can(p.Key) {
			t.Fatalf("admin wildcard should include %s", p.Key)
		}
	}
	if len(admin.Effective()) != len(permissionCatalog) {
		t.Fatalf("effective permission count mismatch: %d", len(admin.Effective()))
	}

	// 仅勾选 k8s:operate 时应自动蕴含 k8s:view，且不包含 k8s:exec
	op := buildPrincipal(&store.UserAccess{
		User: store.User{ID: "u2", Username: "op", RoleID: "r2", RoleName: "ops"},
		Role: store.Role{ID: "r2", Name: "ops", Permissions: []string{"k8s:operate"}, ClusterScope: "selected", ClusterIDs: []string{"c1"}},
	})
	if !op.Can("k8s:operate") || !op.Can("k8s:view") {
		t.Fatal("k8s:operate should imply k8s:view")
	}
	if op.Can("k8s:exec") || op.Can("clusters:view") {
		t.Fatal("unexpected permission granted")
	}
	if !op.ClusterAllowed("c1") || op.ClusterAllowed("c2") {
		t.Fatal("cluster scope filtering failed")
	}
	if op.CanAny("clusters:view", "k8s:view") != true || op.CanAny("ansible:view", "audit:view") != false {
		t.Fatal("CanAny mismatch")
	}
}

func TestDeriveAction(t *testing.T) {
	cases := []struct {
		method, full, action, module string
	}{
		{"POST", "/api/v1/auth/login", "auth.login", "system"},
		{"POST", "/api/v1/clusters", "clusters.create", "clusters"},
		{"PATCH", "/api/v1/clusters/:id", "clusters.update", "clusters"},
		{"DELETE", "/api/v1/clusters/:id", "clusters.delete", "clusters"},
		{"POST", "/api/v1/clusters/:id/check", "clusters.check", "clusters"},
		{"GET", "/api/v1/clusters", "", ""},
		{"GET", "/api/v1/clusters/:id/k8s/pods", "", ""},
		{"GET", "/api/v1/clusters/:id/k8s/pods/:ns/:name/exec", "k8s.pods.exec", "k8s"},
		{"GET", "/api/v1/clusters/:id/k8s/secrets/:ns/:name/data", "k8s.secrets.data.read", "k8s"},
		{"GET", "/api/v1/clusters/:id/k8s/secrets/:ns/:name/yaml", "k8s.secrets.yaml.read", "k8s"},
		{"GET", "/api/v1/clusters/:id/k8s/secrets", "", ""},
		{"GET", "/api/v1/clusters/:id/k8s/configmaps/:ns/:name/data", "", ""},
		{"PUT", "/api/v1/clusters/:id/k8s/deployments/:ns/:name/yaml", "k8s.deployments.update", "k8s"},
		{"DELETE", "/api/v1/clusters/:id/k8s/pods/:ns/:name", "k8s.pods.delete", "k8s"},
		{"POST", "/api/v1/clusters/:id/k8s/deployments/:ns/:name/scale", "k8s.deployments.scale", "k8s"},
		{"POST", "/api/v1/clusters/:id/k8s/nodes/:name/cordon", "k8s.nodes.cordon", "k8s"},
		{"PATCH", "/api/v1/clusters/:id/k8s/nodes/:name/labels", "k8s.nodes.labels", "k8s"},
		{"POST", "/api/v1/datasources/:id/prometheus/query", "", ""},
		{"POST", "/api/v1/datasources/:id/prometheus/query_range", "", ""},
		{"POST", "/api/v1/datasources/:id/elasticsearch/search", "", ""},
		{"POST", "/api/v1/datasources/:id/loki/search", "", ""},
		{"GET", "/api/v1/datasources/:id/loki/labels", "", ""},
		{"POST", "/api/v1/ansible/jobs", "ansible.job.run", "ansible"},
		{"POST", "/api/v1/ansible/jobs/:id/cancel", "ansible.job.cancel", "ansible"},
		{"POST", "/api/v1/ansible/hosts/import", "ansible.host.import", "ansible"},
		{"DELETE", "/api/v1/ansible/hosts/:id", "ansible.host.delete", "ansible"},
		{"POST", "/api/v1/credentials", "ansible.credential.create", "ansible"},
		{"POST", "/api/v1/alert-rules", "alerts.rule.create", "alerts"},
		{"DELETE", "/api/v1/alert-rules/:id", "alerts.rule.delete", "alerts"},
		{"POST", "/api/v1/alert-rules/preview", "", ""},
		{"PUT", "/api/v1/alert-routing", "alerts.routing.update", "alerts"},
		{"POST", "/api/v1/alert-routing/test", "alerts.routing.test", "alerts"},
		{"POST", "/api/v1/alert-routing/preview", "", ""},
		{"POST", "/api/v1/alert-targets", "alerts.target.create", "alerts"},
		{"POST", "/api/v1/dashboards/import", "dashboards.import", "dashboards"},
		{"DELETE", "/api/v1/dashboards/:id", "dashboards.delete", "dashboards"},
		{"POST", "/api/v1/grafana", "grafana.create", "dashboards"},
		{"POST", "/api/v1/users", "users.create", "system"},
		{"PATCH", "/api/v1/users/:id", "users.update", "system"},
		{"DELETE", "/api/v1/roles/:id", "roles.delete", "system"},
		{"PUT", "/api/v1/settings/alert-retention", "settings.alert_retention.update", "system"},
		{"POST", "/api/v1/settings/alert-retention/prune", "settings.alert_retention.prune", "system"},
	}
	for _, c := range cases {
		got := deriveAction(c.method, c.full)
		if got.action != c.action || got.module != c.module {
			t.Errorf("%s %s => %q/%q, want %q/%q", c.method, c.full, got.action, got.module, c.action, c.module)
		}
	}
}
