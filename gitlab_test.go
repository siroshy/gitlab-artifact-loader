package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPublishToGenericRegistry(t *testing.T) {
	const fileContents = "firmware test data"
	const token = "local-test-token"
	const packagePath = "/gitlab/api/v4/projects/group%2Fproject/packages/generic/firmware/1.3.0/firmware-1.3.0.bin"
	const releasePath = "/gitlab/api/v4/projects/group%2Fproject/releases/1.3.0"
	file := filepath.Join(t.TempDir(), "firmware-1.3.0.bin")
	if err := os.WriteFile(file, []byte(fileContents), 0600); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"package only", "with link", "missing release", "failed link"} {
		t.Run(mode, func(t *testing.T) {
			requests := make(chan string, 3)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Method
				if r.Header.Get("PRIVATE-TOKEN") != token {
					t.Error("missing PRIVATE-TOKEN header")
				}
				switch r.Method + " " + r.URL.EscapedPath() {
				case "GET " + releasePath:
					if mode == "missing release" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					fmt.Fprint(w, `{"assets":{"links":[]}}`)
				case "PUT " + packagePath:
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != fileContents {
						t.Errorf("unexpected package body %q, err %v", body, err)
					}
					w.WriteHeader(http.StatusCreated)
				case "POST " + releasePath + "/assets/links":
					if r.FormValue("name") != "firmware-nr-1.3.0.bin" ||
						r.FormValue("url") != "http://"+r.Host+packagePath ||
						r.FormValue("direct_asset_path") != "/firmware-1.3.0.bin" || r.FormValue("link_type") != "package" {
						t.Errorf("unexpected release link %v", r.Form)
					}
					if mode == "failed link" {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					w.WriteHeader(http.StatusCreated)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.EscapedPath())
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			base, _ := url.Parse(server.URL)
			job, err := newUploadJob(uploadDefaults{
				BaseURL: server.URL + "/gitlab", Project: "group/project", Package: "firmware", Version: "1.3.0",
				LocalFile: file, AddToRelease: mode != "package only", AssetName: "firmware-nr-1.3.0.bin",
			}, gitLabToken{Origin: serverOrigin(base), Value: token})
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			uploaded, err := newGitLabClient().publish(context.Background(), job, nil)
			server.Close()
			if uploaded != (mode != "missing release") || (err != nil) != (mode == "missing release" || mode == "failed link") {
				t.Fatalf("publish = (%v, %v)", uploaded, err)
			}
			close(requests)
			var actual []string
			for method := range requests {
				actual = append(actual, method)
			}
			expected := []string{"GET", "PUT", "POST"}
			switch mode {
			case "package only":
				expected = []string{"PUT"}
			case "missing release":
				expected = []string{"GET"}
			}
			if !slices.Equal(actual, expected) {
				t.Errorf("requests %v, want %v", actual, expected)
			}
		})
	}
}

func TestTokenStaysOnConfiguredServer(t *testing.T) {
	base, _ := url.Parse("https://git.example.com")
	token := gitLabToken{Origin: serverOrigin(base), Value: "local-test-token"}
	fields := uploadDefaults{BaseURL: base.String(), URLTemplate: "https://other.example/{filename}", Project: "40", Package: "firmware", Version: "1.0", LocalFile: "firmware.bin"}
	if _, err := newUploadJob(fields, token); err == nil {
		t.Fatal("accepted an upload template pointing to a different server")
	}

	redirected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("followed a redirect to a different server")
	}))
	defer redirected.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirected.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	request, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := newGitLabClient().do(request, token.Value, http.StatusOK)
	if res != nil {
		res.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("redirect failure = %v", err)
	}
}
