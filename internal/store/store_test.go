package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.json")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s, path
}

func TestBootstrapAdminOnlyOnce(t *testing.T) {
	s, _ := openTemp(t)
	u, err := s.BootstrapAdmin("Admin@Example.com ", "Admin User", "hash")
	if err != nil {
		t.Fatalf("BootstrapAdmin: %v", err)
	}
	if u.Role != RoleAdmin || u.Email != "admin@example.com" || u.Name != "Admin User" {
		t.Fatalf("unexpected admin: %+v", u)
	}
	if _, err := s.BootstrapAdmin("second@example.com", "Second", "hash"); !errors.Is(err, ErrConflict) {
		t.Fatalf("second bootstrap error = %v, want ErrConflict", err)
	}
	if s.UserCount() != 1 {
		t.Fatalf("UserCount = %d, want 1", s.UserCount())
	}
}

func TestBootstrapAdminValidation(t *testing.T) {
	s, _ := openTemp(t)
	cases := []struct{ email, name string }{
		{"not-an-email", "Name"},
		{"a@b", "Name"},
		{"a@@b.com", "Name"},
		{"user@example.com", "   "},
	}
	for _, tc := range cases {
		if _, err := s.BootstrapAdmin(tc.email, tc.name, "hash"); !errors.Is(err, ErrValidation) {
			t.Errorf("BootstrapAdmin(%q, %q) err = %v, want ErrValidation", tc.email, tc.name, err)
		}
	}
}

func TestCreateUser(t *testing.T) {
	s, _ := openTemp(t)
	u, err := s.CreateUser("Sam@Example.com", " Sam Rivera ", RoleEditor, "hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.Email != "sam@example.com" || u.Name != "Sam Rivera" || u.Role != RoleEditor {
		t.Fatalf("unexpected user: %+v", u)
	}
	if !strings.HasPrefix(u.ID, "usr_") {
		t.Fatalf("ID = %q, want usr_ prefix", u.ID)
	}
	if _, err := s.CreateUser("sam@example.com", "Other", RoleViewer, "hash"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate email err = %v, want ErrConflict", err)
	}
	if _, err := s.CreateUser("bad", "Bad", RoleViewer, "hash"); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad email err = %v, want ErrValidation", err)
	}
	if _, err := s.CreateUser("ok@example.com", "", RoleViewer, "hash"); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty name err = %v, want ErrValidation", err)
	}
	if _, err := s.CreateUser("ok@example.com", "Ok", Role("owner"), "hash"); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad role err = %v, want ErrValidation", err)
	}
	if got, ok := s.UserByEmail("SAM@example.com"); !ok || got.ID != u.ID {
		t.Fatalf("UserByEmail lookup failed: %+v %v", got, ok)
	}
	if got, ok := s.UserByID(u.ID); !ok || got.Email != u.Email {
		t.Fatalf("UserByID lookup failed: %+v %v", got, ok)
	}
	if _, ok := s.UserByID("usr_missing"); ok {
		t.Fatal("UserByID found missing user")
	}
}

func TestListUsersSortedAndPublic(t *testing.T) {
	s, _ := openTemp(t)
	_, _ = s.CreateUser("c@example.com", "C", RoleViewer, "h")
	_, _ = s.CreateUser("a@example.com", "A", RoleAdmin, "h")
	_, _ = s.CreateUser("b@example.com", "B", RoleEditor, "h")
	users := s.ListUsers()
	if len(users) != 3 {
		t.Fatalf("len = %d, want 3", len(users))
	}
	for i := 1; i < len(users); i++ {
		if users[i-1].Email > users[i].Email {
			t.Fatalf("not sorted: %v", users)
		}
	}
	if _, ok := any(users[0]).(PublicUser); !ok {
		t.Fatal("ListUsers should return PublicUser values")
	}
}

func TestUpdateUserRoleKeepsLastAdmin(t *testing.T) {
	s, _ := openTemp(t)
	admin, _ := s.BootstrapAdmin("admin@example.com", "Admin", "h")
	editor, _ := s.CreateUser("editor@example.com", "Editor", RoleEditor, "h")

	if _, err := s.UpdateUserRole(admin.ID, RoleViewer); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin err = %v, want ErrLastAdmin", err)
	}
	updated, err := s.UpdateUserRole(editor.ID, RoleAdmin)
	if err != nil || updated.Role != RoleAdmin {
		t.Fatalf("promote editor: %+v, %v", updated, err)
	}
	if _, err := s.UpdateUserRole(admin.ID, RoleViewer); err != nil {
		t.Fatalf("demote with two admins: %v", err)
	}
	if _, err := s.UpdateUserRole("usr_missing", RoleViewer); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user err = %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateUserRole(editor.ID, Role("boss")); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad role err = %v, want ErrValidation", err)
	}
}

func TestDeleteUserRemovesSessions(t *testing.T) {
	s, _ := openTemp(t)
	admin, _ := s.BootstrapAdmin("admin@example.com", "Admin", "h")
	user, _ := s.CreateUser("user@example.com", "User", RoleViewer, "h")
	exp := time.Now().Add(time.Hour)
	if err := s.CreateSession("sess-hash", user.ID, exp); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := s.DeleteUser(user.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if s.SessionCount() != 0 {
		t.Fatalf("SessionCount = %d, want 0", s.SessionCount())
	}
	if _, ok := s.SessionUser("sess-hash"); ok {
		t.Fatal("session still resolves after user deletion")
	}
	if err := s.DeleteUser(admin.ID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("delete last admin err = %v, want ErrLastAdmin", err)
	}
	if err := s.DeleteUser("usr_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err = %v, want ErrNotFound", err)
	}
}

func TestSessionsExpire(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s.SetNow(func() time.Time { return now })
	u, _ := s.BootstrapAdmin("admin@example.com", "Admin", "h")
	if err := s.CreateSession("h1", u.ID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, ok := s.SessionUser("h1"); !ok || got.ID != u.ID {
		t.Fatalf("active session lookup failed: %+v %v", got, ok)
	}
	// Creating another session purges the expired one.
	now = now.Add(2 * time.Minute)
	if err := s.CreateSession("h2", u.ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if s.SessionCount() != 1 {
		t.Fatalf("SessionCount = %d, want 1 after purge", s.SessionCount())
	}
	if _, ok := s.SessionUser("h1"); ok {
		t.Fatal("expired session resolved")
	}
	if err := s.DeleteSession("h2"); err != nil {
		t.Fatal(err)
	}
	if s.SessionCount() != 0 {
		t.Fatal("session not deleted")
	}
	if err := s.DeleteSession("missing"); err != nil {
		t.Fatalf("deleting missing session should be a no-op: %v", err)
	}
	if err := s.CreateSession("h3", "usr_missing", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session for missing user err = %v, want ErrNotFound", err)
	}
}

func TestAPIKeys(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.CreateAPIKey("  ", "ff_abc", "hash"); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty name err = %v, want ErrValidation", err)
	}
	k1, err := s.CreateAPIKey("checkout", "ff_prefix1", "hash-1")
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	k2, _ := s.CreateAPIKey("web", "ff_prefix2", "hash-2")
	keys := s.ListAPIKeys()
	if len(keys) != 2 {
		t.Fatalf("keys = %d, want 2", len(keys))
	}
	if keys[0].ID != k1.ID || keys[1].ID != k2.ID {
		t.Fatalf("keys not sorted by creation: %+v", keys)
	}
	got, ok := s.APIKeyByHash("hash-2")
	if !ok || got.ID != k2.ID || got.Name != "web" {
		t.Fatalf("APIKeyByHash: %+v %v", got, ok)
	}
	if _, ok := s.APIKeyByHash("nope"); ok {
		t.Fatal("APIKeyByHash found unknown hash")
	}
	if err := s.DeleteAPIKey(k1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAPIKey(k1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing key err = %v, want ErrNotFound", err)
	}
	if len(s.ListAPIKeys()) != 1 {
		t.Fatalf("expected 1 key after delete")
	}
}

func TestFlagValidationAndKeys(t *testing.T) {
	cases := []FlagInput{
		{Key: "Bad-Key", Name: "x", RolloutPercent: 10},
		{Key: "", Name: "x"},
		{Key: strings.Repeat("a", 65), Name: "x"},
		{Key: "valid-key", Name: "  "},
		{Key: "valid-key", Name: strings.Repeat("n", 121)},
		{Key: "valid-key", Name: "x", Description: strings.Repeat("d", 2001)},
		{Key: "valid-key", Name: "x", RolloutPercent: -1},
		{Key: "valid-key", Name: "x", RolloutPercent: 101},
	}
	s, _ := openTemp(t)
	for i, in := range cases {
		if _, err := s.CreateFlag(in, "admin@example.com"); !errors.Is(err, ErrValidation) {
			t.Errorf("case %d: err = %v, want ErrValidation", i, err)
		}
	}
	for _, key := range []string{"a", "ab-cd", "a_b-9", strings.Repeat("z", 64)} {
		if !ValidFlagKey(key) {
			t.Errorf("ValidFlagKey(%q) = false", key)
		}
	}
}

func TestFlagLifecycle(t *testing.T) {
	s, _ := openTemp(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s.SetNow(func() time.Time { return now })
	f, err := s.CreateFlag(FlagInput{
		Key: "checkout-redesign", Name: " Checkout redesign ", Description: "New flow",
		Enabled: true, RolloutPercent: 25,
		Allow: []string{"beta", "beta", " alice "}, Deny: []string{"bot"},
	}, "admin@example.com")
	if err != nil {
		t.Fatalf("CreateFlag: %v", err)
	}
	if f.Name != "Checkout redesign" || f.Version != 1 || !f.Enabled || f.RolloutPercent != 25 {
		t.Fatalf("unexpected flag: %+v", f)
	}
	if strings.Join(f.Allow, ",") != "alice,beta" || strings.Join(f.Deny, ",") != "bot" {
		t.Fatalf("override lists not cleaned: allow=%v deny=%v", f.Allow, f.Deny)
	}
	if _, err := s.CreateFlag(FlagInput{Key: "checkout-redesign", Name: "Dup"}, "admin@example.com"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate flag err = %v, want ErrConflict", err)
	}
	now = now.Add(time.Minute)
	enabled := false
	rollout := 80
	allow := []string{"zeta"}
	updated, err := s.UpdateFlag("checkout-redesign", FlagPatch{Enabled: &enabled, RolloutPercent: &rollout, Allow: &allow}, "editor@example.com")
	if err != nil {
		t.Fatalf("UpdateFlag: %v", err)
	}
	if updated.Version != 2 || updated.Enabled || updated.RolloutPercent != 80 || updated.UpdatedBy != "editor@example.com" {
		t.Fatalf("unexpected updated flag: %+v", updated)
	}
	if len(updated.Allow) != 1 || updated.Allow[0] != "zeta" {
		t.Fatalf("allow = %v", updated.Allow)
	}
	if len(updated.Deny) != 1 || updated.Deny[0] != "bot" {
		t.Fatalf("deny should be preserved: %v", updated.Deny)
	}
	badName := " "
	if _, err := s.UpdateFlag("checkout-redesign", FlagPatch{Name: &badName}, "editor@example.com"); !errors.Is(err, ErrValidation) {
		t.Fatalf("invalid patch err = %v, want ErrValidation", err)
	}
	if got, ok := s.GetFlag("checkout-redesign"); !ok || got.RolloutPercent != 80 || got.Name != "Checkout redesign" || got.Version != 2 {
		t.Fatalf("failed update should not mutate flag: %+v", got)
	}
	if _, err := s.UpdateFlag("missing", FlagPatch{Enabled: &enabled}, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing flag err = %v, want ErrNotFound", err)
	}
	_, _ = s.CreateFlag(FlagInput{Key: "alpha", Name: "Alpha"}, "admin@example.com")
	list := s.ListFlags()
	if len(list) != 2 || list[0].Key != "alpha" {
		t.Fatalf("ListFlags not sorted: %+v", list)
	}
	if list[0].Allow == nil || list[0].Deny == nil {
		t.Fatal("empty override lists should be non-nil slices")
	}
	if err := s.DeleteFlag("checkout-redesign"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteFlag("checkout-redesign"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err = %v, want ErrNotFound", err)
	}
}

func TestAuditLog(t *testing.T) {
	s, _ := openTemp(t)
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	tick := 0
	s.SetNow(func() time.Time { tick++; return base.Add(time.Duration(tick) * time.Second) })
	for i := 0; i < 5; i++ {
		if _, err := s.AddAudit("admin@example.com", "flag.updated", "f", "detail"); err != nil {
			t.Fatal(err)
		}
	}
	entries := s.ListAudit(3)
	if len(entries) != 3 {
		t.Fatalf("len = %d, want 3", len(entries))
	}
	if !entries[0].At.After(entries[1].At) || !entries[1].At.After(entries[2].At) {
		t.Fatalf("audit not newest first: %+v", entries)
	}
	if !strings.HasPrefix(entries[0].ID, "aud_") {
		t.Fatalf("audit id = %q", entries[0].ID)
	}
	if got := s.ListAudit(0); len(got) != 5 {
		t.Fatalf("default limit len = %d, want 5", len(got))
	}
	if s.AuditCount() != 5 {
		t.Fatalf("AuditCount = %d", s.AuditCount())
	}
}

func TestAuditLimitClamp(t *testing.T) {
	s, _ := openTemp(t)
	for i := 0; i < 510; i++ {
		if _, err := s.AddAudit("a", "b", "c", "d"); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(s.ListAudit(9999)); got != 500 {
		t.Fatalf("clamped len = %d, want 500", got)
	}
}

func TestPersistenceRoundtrip(t *testing.T) {
	s, path := openTemp(t)
	admin, _ := s.BootstrapAdmin("admin@example.com", "Admin", "hash")
	if err := s.CreateSession("sess", admin.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	key, _ := s.CreateAPIKey("svc", "ff_abcdefgh", "keyhash")
	f, _ := s.CreateFlag(FlagInput{Key: "demo", Name: "Demo", Description: "desc", Enabled: true, RolloutPercent: 40, Allow: []string{"u1"}}, admin.Email)
	if _, err := s.AddAudit(admin.Email, "flag.created", f.Key, "created"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".bak", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path + ".bak")

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.UserCount() != 1 || reopened.FlagCount() != 1 || reopened.AuditCount() != 1 || reopened.SessionCount() != 1 {
		t.Fatalf("counts after reopen: users=%d flags=%d audit=%d sessions=%d",
			reopened.UserCount(), reopened.FlagCount(), reopened.AuditCount(), reopened.SessionCount())
	}
	gotUser, ok := reopened.UserByEmail("admin@example.com")
	if !ok || gotUser.PasswordHash != "hash" || gotUser.ID != admin.ID {
		t.Fatalf("user mismatch after reopen: %+v", gotUser)
	}
	gotFlag, ok := reopened.GetFlag("demo")
	if !ok || !gotFlag.Enabled || gotFlag.RolloutPercent != 40 || len(gotFlag.Allow) != 1 || gotFlag.Allow[0] != "u1" {
		t.Fatalf("flag mismatch after reopen: %+v", gotFlag)
	}
	gotKey, ok := reopened.APIKeyByHash("keyhash")
	if !ok || gotKey.ID != key.ID || gotKey.Prefix != "ff_abcdefgh" {
		t.Fatalf("key mismatch after reopen: %+v", gotKey)
	}
	entries := reopened.ListAudit(10)
	if len(entries) != 1 || entries[0].Action != "flag.created" || entries[0].Target != "demo" {
		t.Fatalf("audit mismatch after reopen: %+v", entries)
	}
	if _, ok := reopened.SessionUser("sess"); !ok {
		t.Fatal("session missing after reopen")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 600", info.Mode().Perm())
	}
	// No temp files left behind.
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".flagforge-*.tmp"))
	if len(leftovers) != 0 {
		t.Fatalf("temp files left behind: %v", leftovers)
	}
}

func TestOpenEdgeCases(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(empty)
	if err != nil || s.UserCount() != 0 {
		t.Fatalf("open empty file: %v", err)
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(corrupt); err == nil {
		t.Fatal("Open corrupt file succeeded, want error")
	}
	mem, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.BootstrapAdmin("a@example.com", "A", "h"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nested", "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected file")
	}
}

func TestConcurrentAccess(t *testing.T) {
	s, _ := openTemp(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				_, _ = s.CreateFlag(FlagInput{Key: "f" + string(rune('a'+i)) + "-" + string(rune('a'+j%26)), Name: "F"}, "tester")
				_ = s.ListFlags()
				_ = s.ListAudit(10)
				_ = s.FlagCount()
			}
		}(i)
	}
	wg.Wait()
	if s.FlagCount() == 0 {
		t.Fatal("expected flags after concurrent writes")
	}
}
