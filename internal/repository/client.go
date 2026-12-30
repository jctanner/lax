package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jctanner/lax/internal/utils"
)

type Kind string

const (
	Collections Kind = "collections"
	Roles       Kind = "roles"
)

type Client struct {
	base, cache string
	remote      bool
	Options
	meta RepoMeta
}

type Options struct{ Offline, Refresh bool }

func CachePath(server, cache string) string {
	return filepath.Join(cache, fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(server, "/")))))
}

// Pinned uses a lockfile's checksums directly, without fetching an index.
func Pinned(server, cache string, opts Options, digests map[string]string) (*Client, error) {
	if opts.Offline && opts.Refresh {
		return nil, fmt.Errorf("--offline and --refresh are mutually exclusive")
	}
	c := &Client{base: server, remote: utils.IsURL(server), Options: opts, meta: RepoMeta{ArtifactSHA256: digests}}
	if c.remote {
		u, err := url.Parse(server)
		if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, fmt.Errorf("use an HTTP(S) repository URL without credentials, query or fragment")
		}
		c.base = strings.TrimRight(server, "/")
		c.cache = CachePath(server, cache)
	}
	return c, nil
}

func Open(server, cache string) (*Client, error) { return OpenWithOptions(server, cache, Options{}) }

func OpenWithOptions(server, cache string, opts Options) (*Client, error) {
	c, err := Pinned(server, cache, opts, nil)
	if err != nil {
		return nil, err
	}
	path, err := c.file("repometa.json", "")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &c.meta); err != nil {
		return nil, fmt.Errorf("read repometa.json: %w", err)
	}
	return c, nil
}

func (c *Client) Catalog(kind Kind) (Catalog, error) {
	manifest := c.meta.CollectionManifests
	if kind == Roles {
		manifest = c.meta.RoleManifests
	}
	name := manifest.Filename
	if name == "" {
		return Catalog{}, nil
	}
	if !filepath.IsLocal(name) {
		return nil, fmt.Errorf("invalid metadata path %q", name)
	}
	path, err := c.file(name, manifest.SHA256)
	if err != nil {
		return nil, err
	}
	if kind == Roles {
		manifests, err := ExtractRoleManifestsFromTarGz(path)
		if err != nil {
			return nil, fmt.Errorf("read role metadata: %w", err)
		}
		return roleCatalog(manifests), nil
	}
	return readCatalog(path)
}

func ArtifactKey(kind Kind, s utils.InstallSpec) string {
	return fmt.Sprintf("%s/%s-%s-%s.tar.gz", kind, s.Namespace, s.Name, s.Version)
}

func (c *Client) Digest(kind Kind, s utils.InstallSpec) (string, error) {
	key := ArtifactKey(kind, s)
	if strings.ContainsAny(s.Namespace+s.Name+s.Version, "/\\") {
		return "", fmt.Errorf("invalid artifact path")
	}
	want := c.meta.ArtifactSHA256[key]
	if raw, err := hex.DecodeString(want); err != nil || len(raw) != sha256.Size {
		return "", fmt.Errorf("missing or invalid SHA-256 for %s; rebuild repository metadata with lax createrepo", key)
	}
	return strings.ToLower(want), nil
}

func (c *Client) Prefetch(kind Kind, s utils.InstallSpec) error {
	want, err := c.Digest(kind, s)
	if err != nil {
		return err
	}
	_, err = c.file(ArtifactKey(kind, s), want)
	return err
}

// CopyArtifact verifies the exact bytes staged for extraction, even if the
// repository or shared cache changes during the install.
func (c *Client) CopyArtifact(kind Kind, s utils.InstallSpec, dest string) error {
	key := ArtifactKey(kind, s)
	want, err := c.Digest(kind, s)
	if err != nil {
		return err
	}
	path, err := c.file(key, want)
	if err != nil {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), src)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return fmt.Errorf("SHA-256 mismatch for %s", key)
	}
	return nil
}

// Refresh metadata, but reuse complete artifacts within the same repository.
func (c *Client) file(name, want string) (string, error) {
	if !c.remote {
		path := filepath.Join(c.base, name)
		if want != "" {
			got, err := utils.FileSHA256(path)
			if err != nil {
				return "", err
			}
			if got != want {
				return "", fmt.Errorf("SHA-256 mismatch for %s", name)
			}
		} else if _, err := os.Stat(path); err != nil {
			return "", err
		}
		return path, nil
	}
	path := filepath.Join(c.cache, name)
	if c.Offline {
		if !utils.IsFile(path) {
			return "", fmt.Errorf("offline cache miss for %s", name)
		}
		if want != "" {
			digest, err := utils.FileSHA256(path)
			if err != nil || digest != want {
				return "", fmt.Errorf("offline SHA-256 mismatch for %s", name)
			}
		}
		return path, nil
	}
	if !c.Refresh && want != "" && utils.IsFile(path) {
		if digest, err := utils.FileSHA256(path); err == nil && digest == want {
			return path, nil
		}
		if err := os.Remove(path); err != nil {
			return "", err
		}
	}
	resp, err := http.Get(c.base + "/" + name)
	if err != nil {
		return "", fmt.Errorf("repository download failed for %s", name)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", name, resp.StatusCode)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if want != "" && hex.EncodeToString(h.Sum(nil)) != want {
		return "", fmt.Errorf("SHA-256 mismatch for %s", name)
	}
	if name == "repometa.json" {
		data, err := os.ReadFile(f.Name())
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(data, &RepoMeta{}); err != nil {
			return "", fmt.Errorf("invalid repository metadata: %w", err)
		}
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}
