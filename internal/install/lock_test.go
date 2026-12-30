package install

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
)

func TestLockOfflineAndCache(t *testing.T) {
	repo, project := t.TempDir(), t.TempDir()
	releasePair(t, repo, "1.0.0")
	archive(t, filepath.Join(repo, "roles", "acme-web-1.0.0.tar.gz"), map[string]string{
		"meta/main.yml": "dependencies: [acme.app]\n", "tasks/main.yml": "web",
	})
	if err := repository.CreateRepo(&types.CmdKwargs{DestDir: repo}); err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	files := http.FileServer(http.Dir(repo))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		files.ServeHTTP(w, r)
	}))
	defer server.Close()
	k := types.CmdKwargs{Server: server.URL, CacheDir: t.TempDir(), DestDir: t.TempDir(), RequirementsFile: filepath.Join(project, "requirements.yml"), Prefetch: true}
	const input = "collections: [acme.app]\nroles: [acme.web]\n"
	writeFile(t, k.RequirementsFile, input)
	if err := Lock(&k); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 6 {
		t.Fatalf("expected index, two catalogs and three packages, got %d", hits.Load())
	}
	lock, err := os.ReadFile(lockPath(&k))
	if err != nil {
		t.Fatal(err)
	}
	var l lockFile
	if err := json.Unmarshal(lock, &l); err != nil || len(l.Packages) != 3 || l.Packages[1].Name != "acme.web" || len(l.Packages[1].Dependencies) != 1 {
		t.Fatalf("bad lock %s: %v", lock, err)
	}
	if err := Lock(&k); err != nil {
		t.Fatal(err)
	}
	requireFile(t, lockPath(&k), string(lock))
	if hits.Load() != 7 {
		t.Fatalf("unchanged metadata was downloaded again: %d", hits.Load())
	}
	releasePair(t, repo, "2.0.0")
	k.Offline = true
	hits.Store(0)
	if err := Lock(&k); err != nil {
		t.Fatal(err)
	}
	requireFile(t, lockPath(&k), string(lock))
	if err := Install("", &k, nil); err != nil {
		t.Fatal(err)
	}
	k.Locked = true
	k.Server = ""
	if err := Sync(&k, false); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(k.DestDir, "roles/acme.app/tasks/main.yml"), "1.0.0")
	requireFile(t, filepath.Join(k.DestDir, "collections/ansible_collections/acme/app/README.md"), "1.0.0")
	writeFile(t, k.RequirementsFile, "roles: [acme.web]\n")
	if err := Sync(&k, false); err == nil || !strings.Contains(err.Error(), "requirements differ") {
		t.Fatalf("drift: %v", err)
	}
	writeFile(t, k.RequirementsFile, input)
	k.DestDir = t.TempDir()
	if err := Install(repository.Roles, &k, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(k.DestDir, "collections")); !os.IsNotExist(err) {
		t.Fatal("role install included collections")
	}
	cache := repository.CachePath(server.URL, k.CacheDir)
	manage := func(action string) error { return repository.ManageCache(server.URL, k.CacheDir, action, io.Discard) }
	if err := manage("verify"); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(cache, "roles/acme-app-1.0.0.tar.gz")
	writeFile(t, bad, "invalid")
	if err := manage("verify"); err == nil {
		t.Fatal("corrupt cache verified")
	}
	if err := Sync(&k, false); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("corrupt archive: %v", err)
	}
	requireFile(t, bad, "invalid")
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	if err := Sync(&k, true); err == nil || !strings.Contains(err.Error(), "offline cache miss") {
		t.Fatalf("cold offline: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("offline requests: %d", hits.Load())
	}
	k.Offline = false
	if err := Sync(&k, true); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Fatalf("locked warm fetched extra files: %d", hits.Load())
	}
	k.Server = server.URL
	k.Locked = false
	if err := Install("", &k, nil); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(k.DestDir, "roles/acme.app/tasks/main.yml"), "2.0.0")
	k.Offline = true
	hits.Store(0)
	if err := Sync(&k, false); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(k.DestDir, "roles/acme.app/tasks/main.yml"), "1.0.0")
	stale := filepath.Join(cache, "roles/acme-unused-1.0.0.tar.gz")
	writeFile(t, stale, "old")
	writeFile(t, filepath.Join(cache, "unrelated"), "keep")
	if err := manage("prune"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("orphan not pruned")
	}
	if err := manage("clean"); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(cache, "unrelated"), "keep")
	if err := Install("", &k, nil); err == nil || !strings.Contains(err.Error(), "offline cache miss") {
		t.Fatalf("missing metadata: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("offline operation contacted server")
	}
}

func TestLocalLockAndValidation(t *testing.T) {
	repo := t.TempDir()
	releasePair(t, repo, "1.0.0")
	k := types.CmdKwargs{Server: repo, DestDir: t.TempDir(), RequirementsFile: filepath.Join(t.TempDir(), "requirements.yml"), Offline: true}
	writeFile(t, k.RequirementsFile, "roles: [acme.app]\ncollections: [acme.app]\n")
	if err := Lock(&k); err != nil {
		t.Fatal(err)
	}
	k.Server = ""
	k.Lockfile = lockPath(&k)
	k.RequirementsFile = ""
	if err := Sync(&k, false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(k.Lockfile)
	if err != nil {
		t.Fatal(err)
	}
	var l lockFile
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(l.Server) {
		t.Fatal("local lock uses absolute path")
	}
	l.Packages[0].Dependencies = map[string]string{"acme.missing": "*"}
	if _, _, _, err := l.validate(); err == nil {
		t.Fatal("accepted missing dependency")
	}
	writeFile(t, k.Lockfile, strings.Replace(string(data), l.Packages[0].SHA256, strings.Repeat("a", 64), 1))
	if err := Sync(&k, false); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("tampered lock: %v", err)
	}
}
