package repository

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jctanner/lax/internal/utils"
)

// ManageCache never contacts a server. Only operate on recognized files in
// this repository's namespace, leaving other repositories and user files alone.
func ManageCache(server, cache, action string, out io.Writer) error {
	if !utils.IsURL(server) {
		return fmt.Errorf("specify an HTTP(S) repository with --server")
	}
	root := CachePath(server, cache)
	if info, err := os.Lstat(root); os.IsNotExist(err) {
		if action == "verify" {
			return fmt.Errorf("repository cache is empty")
		}
		fmt.Fprintln(out, "Repository cache is empty")
		return nil
	} else if err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("invalid cache directory")
	}
	expected := map[string]string{}
	if action == "verify" || action == "prune" {
		data, err := os.ReadFile(filepath.Join(root, "repometa.json"))
		if err != nil {
			return err
		}
		var meta RepoMeta
		if err := json.Unmarshal(data, &meta); err != nil {
			return err
		}
		if meta.ArtifactSHA256 == nil {
			return fmt.Errorf("cached metadata lacks artifact digests; refresh it first")
		}
		for key, digest := range meta.ArtifactSHA256 {
			expected[key] = digest
		}
		for _, m := range []RepoMetaFile{meta.CollectionManifests, meta.RoleManifests} {
			if m.Filename != "" {
				expected[m.Filename] = m.SHA256
			}
		}
	}
	var count, removed, invalid int
	var size int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if d.IsDir() {
			if key != "." && key != "roles" && key != "collections" {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		dir := filepath.Dir(rel)
		artifact := (dir == "roles" || dir == "collections") && strings.HasSuffix(key, ".tar.gz")
		if !artifact && key != "repometa.json" && key != "collection_manifests.tar.gz" && key != "role_manifests.tar.gz" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		count++
		size += info.Size()
		want, known := expected[key]
		if action == "clean" || (action == "prune" && artifact && !known) {
			if err := os.Remove(path); err != nil {
				return err
			}
			removed++
		} else if action == "verify" && key != "repometa.json" {
			got, err := utils.FileSHA256(path)
			if err != nil {
				return err
			}
			if !known || want == "" || !strings.EqualFold(want, got) {
				fmt.Fprintf(out, "Unverified: %s\n", key)
				invalid++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Cache: %s\nFiles: %d\nBytes: %d\nRemoved: %d\n", root, count, size, removed)
	if invalid > 0 {
		return fmt.Errorf("%d cache entries could not be verified", invalid)
	}
	return nil
}
