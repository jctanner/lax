package packagemanager

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	"github.com/jctanner/lax/internal/repository"
	"github.com/jctanner/lax/internal/utils"
	"gopkg.in/yaml.v2"
)

type Item struct {
	Kind repository.Kind
	Spec utils.InstallSpec
}

type change struct {
	target    string
	staged    string // empty for an obsolete collection metadata directory
	backup    string
	installed bool
}

// Apply prepares the entire plan on the destination filesystem. The fixed
// work directory also excludes concurrent LAX writers to this destination.
func Apply(dest string, client *repository.Client, plan []Item) (err error) {
	dest, err = filepath.Abs(dest)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	work := filepath.Join(dest, ".lax-install")
	if err = os.Mkdir(work, 0700); err != nil {
		return fmt.Errorf("cannot start install (check for an active or interrupted install): %w", err)
	}
	preserve := false
	defer func() {
		if !preserve {
			err = errors.Join(err, os.RemoveAll(work))
		}
	}()
	var changes []change
	for i, item := range plan {
		s := item.Spec
		archive := filepath.Join(work, fmt.Sprintf("%d.tar.gz", i))
		if err := client.CopyArtifact(item.Kind, s, archive); err != nil {
			return err
		}
		staged := filepath.Join(work, fmt.Sprintf("package-%d", i))
		batch, err := stage(dest, staged, archive, item)
		if err != nil {
			return fmt.Errorf("stage %s.%s: %w", s.Namespace, s.Name, err)
		}
		changes = append(changes, batch...)
		if err := os.Remove(archive); err != nil {
			return err
		}
	}
	// Keep a mapping for manual recovery if the process is interrupted.
	targets := make(map[string]string, len(changes))
	for i, c := range changes {
		targets[fmt.Sprintf("previous-%d", i)] = c.target
	}
	recovery, err := json.MarshalIndent(targets, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, "targets.json"), recovery, 0600); err != nil {
		return err
	}
	if err := commit(work, changes); err != nil {
		if restoreErr := rollback(changes); restoreErr != nil {
			preserve = true
			return errors.Join(err, fmt.Errorf("rollback incomplete; recovery files retained in %s: %w", work, restoreErr))
		}
		return err
	}
	for _, item := range plan {
		s := item.Spec
		fmt.Printf("installed %s: %s.%s==%s\n", item.Kind, s.Namespace, s.Name, s.Version)
	}
	return nil
}

func stage(dest, staged, archive string, item Item) ([]change, error) {
	s := item.Spec
	name := s.Namespace + "." + s.Name
	for _, part := range []string{s.Namespace, s.Name} {
		if !filepath.IsLocal(part) || part == "." || strings.ContainsAny(part, "/\\") {
			return nil, fmt.Errorf("invalid package name %q", name)
		}
	}
	if err := os.Mkdir(staged, 0755); err != nil {
		return nil, err
	}
	if item.Kind == repository.Roles {
		if err := utils.ExtractRoleTarGz(archive, staged); err != nil {
			return nil, err
		}
		data, err := yaml.Marshal(map[string]string{"install_date": time.Now().Format("Mon 02 Jan 2006 03:04:05 PM "), "version": s.Version})
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(staged, "meta", ".galaxy_install_info"), data, 0644); err != nil {
			return nil, err
		}
		return []change{{target: filepath.Join(dest, "roles", name), staged: staged}}, nil
	}
	if err := utils.ExtractTarGz(archive, staged); err != nil {
		return nil, err
	}
	manifest, err := os.ReadFile(filepath.Join(staged, "MANIFEST.json"))
	if err != nil {
		return nil, err
	}
	var m repository.CollectionManifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, err
	}
	info := m.CollectionInfo
	if info.Namespace != s.Namespace || info.Name != s.Name || info.Version != s.Version {
		return nil, fmt.Errorf("collection manifest does not match %s %s", name, s.Version)
	}
	root := filepath.Join(dest, "collections", "ansible_collections")
	metadata := staged + ".info"
	if err := os.Mkdir(metadata, 0755); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(map[string]string{"namespace": s.Namespace, "name": s.Name, "version": s.Version, "format_version": "1.0.0", "download_url": "", "server": "", "version_url": ""}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(metadata, "GALAXY.tml"), data, 0644); err != nil {
		return nil, err
	}
	current := name + "-" + s.Version + ".info"
	changes := []change{
		{target: filepath.Join(root, s.Namespace, s.Name), staged: staged},
		{target: filepath.Join(root, current), staged: metadata},
	}
	entries, err := os.ReadDir(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == current || !strings.HasPrefix(e.Name(), name+"-") || !strings.HasSuffix(e.Name(), ".info") {
			continue
		}
		version := strings.TrimSuffix(strings.TrimPrefix(e.Name(), name+"-"), ".info")
		if _, err := semver.Parse(version); err == nil {
			changes = append(changes, change{target: filepath.Join(root, e.Name())})
		}
	}
	return changes, nil
}

func commit(work string, changes []change) error {
	for i := range changes {
		c := &changes[i]
		if err := os.MkdirAll(filepath.Dir(c.target), 0755); err != nil {
			return err
		}
		if info, err := os.Lstat(c.target); err == nil {
			if !info.IsDir() {
				return fmt.Errorf("refusing to replace non-directory %s", c.target)
			}
			backup := filepath.Join(work, fmt.Sprintf("previous-%d", i))
			if err := os.Rename(c.target, backup); err != nil {
				return err
			}
			c.backup = backup
		} else if !os.IsNotExist(err) {
			return err
		}
		if c.staged != "" {
			if err := os.Rename(c.staged, c.target); err != nil {
				return err
			}
			c.installed = true
		}
	}
	return nil
}

func rollback(changes []change) error {
	var result error
	for i := len(changes) - 1; i >= 0; i-- {
		c := changes[i]
		if c.installed {
			if err := os.Rename(c.target, c.staged); err != nil {
				result = errors.Join(result, err)
				continue
			}
		}
		if c.backup != "" {
			result = errors.Join(result, os.Rename(c.backup, c.target))
		}
	}
	return result
}
