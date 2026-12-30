package galaxy_sync

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestGalaxyCredentials(t *testing.T) {
	const refresh = "private-refresh"
	const access = "private-access"
	var logs bytes.Buffer
	oldOutput, oldLevel := logrus.StandardLogger().Out, logrus.GetLevel()
	logrus.SetOutput(&logs)
	logrus.SetLevel(logrus.DebugLevel)
	defer logrus.SetOutput(oldOutput)
	defer logrus.SetLevel(oldLevel)
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" || r.Method != "GET" {
			t.Error("credentials forwarded to foreign origin")
		}
		fmt.Fprint(w, "artifact")
	}))
	defer foreign.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if r.FormValue("refresh_token") != refresh {
				t.Error("missing refresh token")
			}
			fmt.Fprintf(w, `{"access_token":%q}`, access)
		case "/reject":
			http.Error(w, refresh+access, http.StatusUnauthorized)
		case "/malformed":
			fmt.Fprintf(w, `{"error":%q}`, refresh)
		case "/redirect":
			http.Redirect(w, r, foreign.URL, http.StatusTemporaryRedirect)
		case "/artifact":
			if r.Header.Get("Authorization") != "Bearer "+access {
				t.Error("missing authorization")
			}
			http.Redirect(w, r, foreign.URL, http.StatusFound)
		default:
			fmt.Fprint(w, `{"download_url":"https://example.org/?signed=private-signed"}`)
		}
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	dir := t.TempDir()
	newClient := func(endpoint string) (CachedGalaxyClient, error) {
		return NewCachedGalaxyClient(server.URL, server.URL+endpoint, refresh, "", dir)
	}
	for _, path := range []string{"/reject", "/malformed", "/redirect"} {
		if _, err := newClient(path); err == nil {
			t.Fatal("accepted failed authentication")
		} else {
			logs.WriteString(err.Error())
		}
	}
	c, err := newClient("/token")
	if err != nil {
		t.Fatal(err)
	}
	for i, u := range []string{server.URL + "/artifact?signed=private-signed", foreign.URL} {
		if err := c.download(u, filepath.Join(dir, fmt.Sprint(i)), ""); err != nil {
			t.Fatal(err)
		}
	}
	badPath := filepath.Join(dir, "bad")
	if err := c.download(foreign.URL, badPath, strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted invalid upstream digest")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatal("saved corrupt download")
	}
	cache := filepath.Join(dir, "response")
	if err := c.fetchCollectionVersionDetailsFromServer(server.URL+"/details", cache, &CollectionVersionDetail{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("authenticated response cached")
	}
	for _, secret := range []string{refresh, access, "private-signed"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("secret in log or error")
		}
	}
}
