package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"opshub/internal/crypto"
	"opshub/internal/kube"
	"opshub/internal/store"
	"opshub/internal/topology"
)

// 拓扑的权限口径：查看跟 k8s:view，编辑跟 k8s:operate，且都受集群范围限制。
func TestTopologyGuard(t *testing.T) {
	build := func(p *Principal) *gin.Engine {
		r := gin.New()
		g := r.Group("/api/v1/clusters/:id/topology", func(c *gin.Context) { c.Set("principal", p) })
		g.Use((&Server{}).topologyGuard())
		g.GET("", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		g.PUT("", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		return r
	}
	call := func(r *gin.Engine, method string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, "/api/v1/clusters/c1/topology", nil))
		if w.Code != code {
			t.Fatalf("%s expected %d, got %d: %s", method, code, w.Code, w.Body.String())
		}
	}

	none := build(&Principal{Username: "u", Perms: map[string]bool{}})
	call(none, "GET", http.StatusForbidden)
	call(none, "PUT", http.StatusForbidden)

	viewer := build(&Principal{Username: "u", Perms: map[string]bool{"k8s:view": true}})
	call(viewer, "GET", http.StatusNoContent)
	call(viewer, "PUT", http.StatusForbidden)

	editor := build(&Principal{Username: "u", Perms: map[string]bool{"k8s:view": true, "k8s:operate": true}})
	call(editor, "GET", http.StatusNoContent)
	call(editor, "PUT", http.StatusNoContent)

	// 集群不在角色范围内时，即便有权限也拒绝。
	scoped := build(&Principal{Username: "u", Perms: map[string]bool{"k8s:view": true, "k8s:operate": true},
		ClusterScope: "selected", ClusterIDs: map[string]bool{"other": true}})
	call(scoped, "GET", http.StatusForbidden)
	call(scoped, "PUT", http.StatusForbidden)
}

// 拓扑配置的保存 / 校验 / 冲突 / 读取，走真实 Postgres。
func TestPostgresTopologyAPI(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	box, err := crypto.NewBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	cl, err := db.CreateCluster(ctx, &store.Cluster{Name: "topo-api", Status: "online", KubeconfigEnc: []byte("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{store: db, box: box, kube: kube.NewManager(db, box)}
	server.topology = topology.NewBuilder(db, box)

	router := gin.New()
	principal := &Principal{UserID: "00000000-0000-0000-0000-000000000001", Username: "tester",
		Perms: map[string]bool{"k8s:view": true, "k8s:operate": true, "clusters:view": true}}
	server.registerTopology(router.Group("/api/v1", func(c *gin.Context) { c.Set("principal", principal) }))
	base := "/api/v1/clusters/" + cl.ID + "/topology"

	do := func(method, path, body string, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s expected %d, got %d: %s", method, path, code, w.Code, w.Body.String())
		}
		out := map[string]any{}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("bad json: %v", err)
		}
		return out
	}

	// 非法节点 ID（自动发现保留前缀）在落库前被归一化拦下，返回 400。
	bad := `{"discovery":{"namespaces":["default"]},"nodes":[{"id":"k8s:svc:default/web","name":"Web"}],"edges":[],"positions":{}}`
	if resp := do("PUT", base, bad, http.StatusBadRequest); resp["code"] == float64(0) {
		t.Fatalf("invalid node id should fail")
	}

	// 首次保存成功，版本从 0 变 1，updatedBy 取自当前用户。
	good := `{"discovery":{"namespaces":[" default ","default"]},"nodes":[{"id":"gw","name":" Gateway ","role":"网关"}],"edges":[],"positions":{"gw":{"x":10.25,"y":20}}}`
	resp := do("PUT", base, good, http.StatusOK)
	saved := resp["data"].(map[string]any)
	if saved["version"] != float64(1) || saved["updatedBy"] != "tester" {
		t.Fatalf("save result wrong: %+v", saved)
	}
	nodes := saved["nodes"].([]any)
	if len(nodes) != 1 || nodes[0].(map[string]any)["name"] != "Gateway" {
		t.Fatalf("doc should be normalized on save: %+v", saved)
	}

	// 带着旧版本号再保存 → 409，不覆盖别人的修改。
	stale := strings.TrimSuffix(good, "}") + `,"version":0}`
	do("PUT", base, stale, http.StatusConflict)

	// 读取返回保存后的文档，并且标明当前用户能编辑。
	meta := do("GET", base, "", http.StatusOK)["data"].(map[string]any)
	def := meta["definition"].(map[string]any)
	if def["version"] != float64(1) || len(def["nodes"].([]any)) != 1 || meta["canEdit"] != true {
		t.Fatalf("get wrong: %+v", meta)
	}
	// 集群 kubeconfig 是假数据，连不上集群时命名空间列表为空但不报错。
	if nss, ok := meta["namespaces"].([]any); !ok || len(nss) != 0 {
		t.Fatalf("namespaces should degrade to empty: %+v", meta["namespaces"])
	}

	// 带上正确版本号继续保存成功，版本递增到 2。
	updated := strings.Replace(good, `"nodes":[`, `"nodes":[{"id":"db","name":"DB","role":"数据库"},`, 1)
	updated = strings.TrimSuffix(updated, "}") + `,"version":1}`
	resp = do("PUT", base, updated, http.StatusOK)
	if resp["data"].(map[string]any)["version"] != float64(2) {
		t.Fatalf("second save version wrong: %+v", resp["data"])
	}

	// 非 JSON 请求体直接 400；不存在的集群（非法 UUID 路径）也不应 200。
	do("PUT", base, "not json", http.StatusBadRequest)
	do("GET", "/api/v1/clusters/not-a-uuid/topology", "", http.StatusNotFound)

	// 快照：builder 存在但集群不可连，返回错误而不是空快照；服务未初始化时明确 503。
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", base+"/snapshot", nil))
	if w.Code == http.StatusOK {
		t.Fatalf("snapshot with unreachable cluster must not succeed: %s", w.Body.String())
	}
}
