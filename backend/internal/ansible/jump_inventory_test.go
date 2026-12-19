package ansible

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"opshub/internal/store"
)

// 跳板机的 inventory/ssh_config 生成是「真实环境出过问题」的地方，
// 这两个约束一旦回退，Ansible 会直接连不上（且报错很难懂），因此单独锁住。

func testTarget() store.Host {
	return store.Host{
		ID: "t-0001", Name: "target", Address: "10.0.0.9", Port: 22,
		Username: "ops", Group: "g", Enabled: true, Version: 1,
		HostKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIKHbY2RxH/9QJOHkg73Bh3lFDZ9ORH4C6Eos4jo9a+Y",
	}
}

func testJump() store.Host {
	return store.Host{
		ID: "j-0001", Name: "bastion", Address: "10.0.0.1", Port: 2223,
		Username: "jump", Group: "g", Enabled: true, Version: 1,
		HostKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIL4s8xrSn6+E3XfcGOBOL/pOc7BXO7F/izbfybtF35zT",
	}
}

// 带跳板时，inventory 只能指向 ssh_config 里的目标别名，且命令行上不得出现 %h/%p。
//
// 历史问题：把 `-o ProxyCommand=ssh ... -W %h:%p alias` 直接塞进 ssh_common_args 时，
//   - %h/%p 只在 ssh_config 内展开，命令行会被原样交给 -W，ssh 报
//     "Bad stdio forwarding specification '%h:%p'"；
//   - Ansible 还会按 shlex 二次切分 ssh_common_args，ProxyCommand 被截断后
//     sshpass 会把 ssh 的 -F 当成自己的选项，报 "sshpass: unrecognized option: F"。
func TestInventoryJumpUsesSSHConfig(t *testing.T) {
	target := testTarget()
	plan := &jumpPlan{
		byHost:  map[string][]JumpHop{target.ID: {{Host: testJump(), Kind: "password"}}},
		prefix:  map[string]string{jumpAlias(testJump()): "sshpass -f /tmp/x.pw"},
		targets: []store.Host{target},
	}
	raw, err := inventory(store.JobSpec{Hosts: []store.Host{target}}, plan, "ssh_config")
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "%h") || strings.Contains(text, "%p") {
		t.Fatalf("inventory 命令行里不应出现 %%h/%%p（只有 ssh_config 会展开）:\n%s", text)
	}
	if strings.Contains(text, "ProxyCommand") {
		t.Fatalf("ProxyCommand 必须由 ssh_config 承载，不能进 ssh_common_args:\n%s", text)
	}
	var inv map[string]any
	if err := json.Unmarshal(raw, &inv); err != nil {
		t.Fatalf("inventory 不是合法 JSON: %v", err)
	}
	children := inv["all"].(map[string]any)["children"].(map[string]any)
	host := children["g"].(map[string]any)["hosts"].(map[string]any)["target"].(map[string]any)
	if got := host["ansible_host"]; got != plan.targetAlias(target) {
		t.Fatalf("ansible_host 应指向 ssh_config 别名，实际 %v", got)
	}
	if _, ok := host["ansible_port"]; ok {
		t.Fatalf("经跳板的目标端口由 ssh_config 提供，不应再写进 inventory")
	}
	if args, _ := host["ansible_ssh_common_args"].(string); !strings.Contains(args, "-F ssh_config") {
		t.Fatalf("ssh_common_args 需要带 -F ssh_config，实际 %q", args)
	}
}

// 没有跳板时，inventory 必须与历史行为完全一致（地址、端口直接写在 inventory 里）。
func TestInventoryDirectUnchanged(t *testing.T) {
	target := testTarget()
	raw, err := inventory(store.JobSpec{Hosts: []store.Host{target}}, nil, "")
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	text := string(raw)
	for _, want := range []string{`"ansible_host":"10.0.0.9"`, `"ansible_port":22`, "pinned_hosts"} {
		if !strings.Contains(text, want) {
			t.Fatalf("直连 inventory 缺少 %s:\n%s", want, text)
		}
	}
}

// ssh_config 里目标机要有自己的 Host 段，并带 ProxyCommand；
// 否则 ProxyCommand 无处可放，上一处的 inventory 指向就会悬空。
func TestRenderTargetSection(t *testing.T) {
	target := testTarget()
	jump := testJump()
	plan := &jumpPlan{
		byHost:  map[string][]JumpHop{target.ID: {{Host: jump, Kind: "password"}}},
		prefix:  map[string]string{jumpAlias(jump): "sshpass -f /tmp/x.pw"},
		targets: []store.Host{target},
		entries: []jumpEntry{{alias: jumpAlias(jump), host: jump}},
	}
	cfg := plan.render("/tmp/job/ssh_config")
	block := cfg[strings.Index(cfg, "Host "+plan.targetAlias(target)):]
	if !strings.Contains(block, "HostName 10.0.0.9") || !strings.Contains(block, "Port 22") {
		t.Fatalf("目标机 Host 段缺少 HostName/Port:\n%s", cfg)
	}
	if !strings.Contains(block, "ProxyCommand sshpass -f /tmp/x.pw ssh -F /tmp/job/ssh_config") ||
		!strings.Contains(block, "-W %h:%p "+jumpAlias(jump)) {
		t.Fatalf("目标机 Host 段缺少正确的 ProxyCommand:\n%s", cfg)
	}
}

// 跳板机的密码必须落成 0600 文件，并且只能通过 sshpass -f 引用（不进命令行/ps）。
func TestBuildJumpPlanPasswordFile(t *testing.T) {
	dir := t.TempDir()
	target := testTarget()
	jump := testJump()
	plan, err := buildJumpPlan(dir, map[string][]JumpHop{target.ID: {{Host: jump, Kind: "password", Secret: []byte("s3cret")}}})
	if err != nil {
		t.Fatalf("buildJumpPlan: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".pw") {
		t.Fatalf("应只落地一个密码文件，实际 %v", entries)
	}
	path := filepath.Join(dir, entries[0].Name())
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("密码文件权限应为 0600，实际 %v", info.Mode().Perm())
	}
	if prefix := plan.prefix[jumpAlias(jump)]; prefix != "sshpass -f "+path {
		t.Fatalf("密码认证前缀应为 sshpass -f <文件>，实际 %q", prefix)
	}
}

// 同一台跳板机被多台目标复用时只应写一份配置，避免 ssh_config 出现重复 Host 段。
func TestBuildJumpPlanDeduplicates(t *testing.T) {
	dir := t.TempDir()
	jump := testJump()
	a, b := testTarget(), testTarget()
	b.ID, b.Name = "t-0002", "target2"
	plan, err := buildJumpPlan(dir, map[string][]JumpHop{
		a.ID: {{Host: jump, Kind: "key", Secret: []byte("dummy")}},
		b.ID: {{Host: jump, Kind: "key", Secret: []byte("dummy")}},
	})
	if err != nil {
		t.Fatalf("buildJumpPlan: %v", err)
	}
	if len(plan.entries) != 1 {
		t.Fatalf("同一跳板机应只保留一份配置，实际 %d 份", len(plan.entries))
	}
}