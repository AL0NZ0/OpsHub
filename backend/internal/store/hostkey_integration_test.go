package store

import (
	"os"
	"testing"
)

// TestPostgresRotateHostKey 验证公钥轮换的原子性与并发安全：
// 只有旧公钥仍然匹配时才替换，重复调用幂等，过期旧值不会覆盖新公钥。
func TestPostgresRotateHostKey(t *testing.T) {
	dbURL := os.Getenv("OPSHUB_TEST_DB_URL")
	if dbURL == "" {
		t.Skip("set OPSHUB_TEST_DB_URL to an empty disposable database")
	}
	ctx := t.Context()
	db, err := Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 重复运行时先清掉上一次留下的夹具，保证可重入。
	if _, err := db.Pool.Exec(ctx, `DELETE FROM ansible_hosts WHERE name='rotate-fixture'`); err != nil {
		t.Fatal(err)
	}

	h, err := db.SaveHost(ctx, Host{
		Name: "rotate-fixture", Address: "127.0.0.1", Port: 22, Group: "fixture",
		Enabled: true, Username: "root", HostKey: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOLDKEY",
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	// 旧公钥不匹配时拒绝替换（防止并发覆盖）。
	if ok, err := db.RotateHostKey(ctx, h.ID, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIWRONGKEY", "ssh-ed25519 NEWKEY"); err != nil || ok {
		t.Fatalf("stale expected key must be rejected: ok=%v err=%v", ok, err)
	}

	const newKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINEWKEY"
	ok, err := db.RotateHostKey(ctx, h.ID, h.HostKey, newKey)
	if err != nil || !ok {
		t.Fatalf("rotate failed: ok=%v err=%v", ok, err)
	}

	got, err := db.Hosts(ctx, []string{h.ID})
	if err != nil || len(got) != 1 {
		t.Fatalf("reload failed: %v %v", got, err)
	}
	if got[0].HostKey != newKey {
		t.Fatalf("host key not rotated: %q", got[0].HostKey)
	}
	if got[0].KeyRotateCount != 1 || got[0].KeyRotatedAt == nil {
		t.Fatalf("rotation trace missing: count=%d at=%v", got[0].KeyRotateCount, got[0].KeyRotatedAt)
	}
	// 轮换不应改变配置版本，否则进行中的 SSH 会话会被判定为「主机已变更」。
	if got[0].Version != h.Version {
		t.Fatalf("version must stay unchanged on rotation: before=%d after=%d", h.Version, got[0].Version)
	}

	// 用已过期的旧公钥再轮换应返回 false（库里已是新公钥），且不重复累加计数。
	// 这一语义很重要：expected 不匹配时必须报告失败，否则会掩盖调用方拿错快照的问题。
	if ok, err := db.RotateHostKey(ctx, h.ID, h.HostKey, newKey); err != nil || ok {
		t.Fatalf("rotate with stale expected must report false: ok=%v err=%v", ok, err)
	}
	if again, _ := db.Hosts(ctx, []string{h.ID}); again[0].KeyRotateCount != 1 {
		t.Fatalf("stale rotate must not bump counter: %d", again[0].KeyRotateCount)
	}
	// 用当前公钥再轮换到第三把钥匙应成功，计数累加到 2。
	const thirdKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITHIRDKEY"
	if ok, err := db.RotateHostKey(ctx, h.ID, newKey, thirdKey); err != nil || !ok {
		t.Fatalf("second rotation failed: ok=%v err=%v", ok, err)
	}
	if again, _ := db.Hosts(ctx, []string{h.ID}); again[0].KeyRotateCount != 2 || again[0].HostKey != thirdKey {
		t.Fatalf("second rotation not recorded: count=%d key=%q", again[0].KeyRotateCount, again[0].HostKey)
	}

	// 空值一律拒绝。
	if ok, _ := db.RotateHostKey(ctx, h.ID, "", newKey); ok {
		t.Fatal("empty expected must be rejected")
	}
	if ok, _ := db.RotateHostKey(ctx, h.ID, newKey, ""); ok {
		t.Fatal("empty new key must be rejected")
	}
}