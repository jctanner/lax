package install

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
)

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func requireFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s: got %q, %v; want %q", path, data, err, want)
	}
}

func releasePair(t *testing.T, repo, version string) {
	archive(t, filepath.Join(repo, "collections", "acme-app-"+version+".tar.gz"), map[string]string{
		"MANIFEST.json": fmt.Sprintf(`{"collection_info":{"namespace":"acme","name":"app","version":%q}}`, version),
		"FILES.json":    `{"files":[]}`, "README.md": version,
	})
	archive(t, filepath.Join(repo, "roles", "acme-app-"+version+".tar.gz"), map[string]string{
		"wrapper/meta/main.yml":  "galaxy_info: {namespace: acme, role_name: app}\n",
		"wrapper/tasks/main.yml": version,
	})
	if err := repository.CreateRepo(&types.CmdKwargs{DestDir: repo}); err != nil {
		t.Fatal(err)
	}
}

func TestMixedUpgradeRollback(t *testing.T) {
	k := types.CmdKwargs{Server: t.TempDir(), DestDir: t.TempDir(), CacheDir: t.TempDir(), RequirementsFile: filepath.Join(t.TempDir(), "requirements.yml")}
	writeFile(t, k.RequirementsFile, "collections: [acme.app]\nroles: [acme.app]\n")
	releasePair(t, k.Server, "1.0.0")
	if err := Install("", &k, nil); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(k.DestDir, "collections", "ansible_collections")
	col := filepath.Join(root, "acme", "app")
	role := filepath.Join(k.DestDir, "roles", "acme.app")
	oldInfo := filepath.Join(root, "acme.app-1.0.0.info")
	for _, p := range []string{col, role} {
		writeFile(t, filepath.Join(p, "obsolete"), "old")
	}
	releasePair(t, k.Server, "2.0.0")
	// Force failure after the collection and its metadata have been swapped.
	if err := os.Rename(role, role+".saved"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, role, "blocker")
	if err := Install("", &k, nil); err == nil || !strings.Contains(err.Error(), "non-directory") {
		t.Fatalf("expected commit failure: %v", err)
	}
	requireFile(t, role, "blocker")
	requireFile(t, filepath.Join(col, "README.md"), "1.0.0")
	requireFile(t, filepath.Join(col, "obsolete"), "old")
	if _, err := os.Stat(oldInfo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "acme.app-2.0.0.info")); !os.IsNotExist(err) {
		t.Fatal("new metadata survived rollback")
	}
	if err := os.Remove(role); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(role+".saved", role); err != nil {
		t.Fatal(err)
	}
	if err := Install("", &k, nil); err != nil {
		t.Fatal(err)
	}
	requireFile(t, filepath.Join(col, "README.md"), "2.0.0")
	requireFile(t, filepath.Join(role, "tasks", "main.yml"), "2.0.0")
	for _, p := range []string{oldInfo, filepath.Join(col, "obsolete"), filepath.Join(role, "obsolete"), filepath.Join(k.DestDir, ".lax-install")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("leftover %s: %v", p, err)
		}
	}
}

func TestArtifactVerification(t *testing.T) {
	for _, kind := range []repository.Kind{repository.Collections, repository.Roles} {
		t.Run(string(kind), func(t *testing.T) {
			repo := t.TempDir()
			releasePair(t, repo, "1.0.0")
			server := httptest.NewServer(http.FileServer(http.Dir(repo)))
			defer server.Close()
			k := types.CmdKwargs{Server: server.URL, CacheDir: t.TempDir(), DestDir: t.TempDir()}
			run := func() error { return Install(kind, &k, []string{"acme.app"}) }
			if err := run(); err != nil {
				t.Fatal(err)
			}
			name := "acme-app-1.0.0.tar.gz"
			cached, err := filepath.Glob(filepath.Join(k.CacheDir, "*", string(kind), name))
			if err != nil || len(cached) != 1 {
				t.Fatalf("cache %v: %v", cached, err)
			}
			writeFile(t, cached[0], "corrupt")
			if err := run(); err != nil {
				t.Fatal("cache repair:", err)
			}
			writeFile(t, cached[0], "corrupt")
			writeFile(t, filepath.Join(repo, string(kind), name), "wrong bytes")
			for _, source := range []string{server.URL, repo} {
				k.Server = source
				if err := run(); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
					t.Fatalf("%s: %v", source, err)
				}
			}
			if _, err := os.Stat(cached[0]); !os.IsNotExist(err) {
				t.Fatal("bad cache persisted")
			}
			metaPath := filepath.Join(repo, "repometa.json")
			data, err := os.ReadFile(metaPath)
			if err != nil {
				t.Fatal(err)
			}
			var meta repository.RepoMeta
			if err := json.Unmarshal(data, &meta); err != nil {
				t.Fatal(err)
			}
			meta.ArtifactSHA256 = nil
			data, err = json.Marshal(meta)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, metaPath, string(data))
			if err := run(); err == nil || !strings.Contains(err.Error(), "rebuild") {
				t.Fatalf("missing digest accepted: %v", err)
			}
		})
	}
}
