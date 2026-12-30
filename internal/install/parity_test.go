package install

import (
	"archive/tar"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/types"
)

func archive(t *testing.T, filename string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filename)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	for _, close := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMixedInstall(t *testing.T) {
	repo := t.TempDir()
	archive(t, filepath.Join(repo, "collections", "acme-app-2.0.0.tar.gz"), map[string]string{
		"MANIFEST.json": `{"collection_info":{"namespace":"acme","name":"app","version":"2.0.0"}}`,
		"FILES.json":    `{"files":[]}`, "README.md": "collection",
	})
	role := func(name, version, deps string) {
		archive(t, filepath.Join(repo, "roles", "acme-"+name+"-"+version+".tar.gz"), map[string]string{
			"wrapper/meta/main.yml":  "galaxy_info: {namespace: acme, role_name: " + name + "}\ndependencies: " + deps + "\n",
			"wrapper/tasks/main.yml": version,
		})
	}
	role("lib", "1.0.0", "[]")
	role("lib", "2.0.0", "[]")
	role("app", "1.0.0", "[{role: acme.lib, version: '<2.0.0'}]")
	role("app", "2.0.0", "[{src: acme.lib, version: '>=2.0.0'}]")
	role("old", "1.0.0", "[{name: acme.lib, version: '1.0.0'}]")
	role("broken", "1.0.0", "[acme.absent]")
	if err := repository.CreateRepo(&types.CmdKwargs{DestDir: repo}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.FileServer(http.Dir(repo)))
	defer server.Close()
	cache := t.TempDir()
	for _, source := range []string{repo, server.URL} {
		k := types.CmdKwargs{Server: source, CacheDir: cache, RequirementsFile: filepath.Join(t.TempDir(), "requirements.yml")}
		write := func(data string) {
			if err := os.WriteFile(k.RequirementsFile, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("collections: [acme.app]\nroles: [acme.app, {src: acme.old}]\n")
		for _, kind := range []repository.Kind{"", repository.Collections, repository.Roles, repository.Roles} {
			k.DestDir = t.TempDir()
			if err := Install(kind, &k, nil); err != nil {
				t.Fatal(err)
			}
			for path, want := range map[string]string{"roles/acme.app/tasks/main.yml": "1.0.0", "roles/acme.lib/tasks/main.yml": "1.0.0", "collections/ansible_collections/acme/app/README.md": "collection"} {
				got, err := os.ReadFile(filepath.Join(k.DestDir, path))
				if kind != "" && !strings.HasPrefix(path, string(kind)+"/") {
					if !os.IsNotExist(err) {
						t.Fatalf("unexpected %s", path)
					}
				} else if err != nil || string(got) != want {
					t.Fatalf("%s %s: got %q %v", source, path, got, err)
				}
			}
		}
		k.DestDir = t.TempDir()
		write("collections: [acme.app]\nroles: [acme.app:2.0.0, acme.old]\n")
		if err := Install("", &k, nil); err == nil {
			t.Fatal("expected conflict")
		}
		if entries, err := os.ReadDir(k.DestDir); err != nil || len(entries) != 0 {
			t.Fatal("partial install", entries, err)
		}
		write("- src: acme.app\n  version: 2.0.0\n")
		if err := Install(repository.Roles, &k, nil); err != nil {
			t.Fatal(err)
		}
		client, err := repository.Open(source, cache)
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := client.Catalog(repository.Roles)
		if err != nil {
			t.Fatal(err)
		}
		report := catalog.CheckClosure()
		if len(report.Broken) != 1 || !strings.Contains(report.Broken[0], "acme.absent") {
			t.Fatalf("%+v", report)
		}
	}
}
