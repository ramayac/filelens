package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func newTarGzAsset(t *testing.T, binBytes []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "filelens",
		Mode:     0o755,
		Size:     int64(len(binBytes)),
		Typeflag: tar.TypeReg,
	})
	_, _ = tw.Write(binBytes)
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

func newUpgradeServer(t *testing.T, tag, assetName string, assetData []byte, expectedHash string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/"+tag, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/"+tag+"/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  %s\n", expectedHash, assetName)
	})
	mux.HandleFunc("/releases/download/"+tag+"/"+assetName, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(assetData)
	})
	return httptest.NewServer(mux)
}

func TestMatchAsset(t *testing.T) {
	if !matchAsset("filelens_0.1.0_linux_amd64.tar.gz", "linux", "amd64") {
		t.Error("expected linux/amd64 tar.gz to match")
	}
	if matchAsset("filelens_0.1.0_linux_amd64.deb", "linux", "amd64") {
		t.Error("expected .deb not to match binary archive")
	}
	if matchAsset("filelens_0.1.0_darwin_arm64.tar.gz", "linux", "amd64") {
		t.Error("expected darwin/arm64 not to match linux/amd64")
	}
}

func TestUpgradeSuccessAndChecksumMismatch(t *testing.T) {
	origAtt := attestationVerifier
	origVer := versionVerifier
	origTok := tokenProvider
	defer func() {
		attestationVerifier = origAtt
		versionVerifier = origVer
		tokenProvider = origTok
	}()
	tokenProvider = func() string { return "" }
	attestationVerifier = func(baseURL, assetPath string) (VerificationStatus, string, error) {
		return StatusVerified, "stubbed", nil
	}
	versionVerifier = func(executablePath string) (string, error) {
		return "filelens v0.2.0", nil
	}

	assetData := newTarGzAsset(t, []byte("new-binary"))
	assetName := fmt.Sprintf("filelens_0.2.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)

	// 1. Valid checksum succeeds and replaces binary
	srv := newUpgradeServer(t, "v0.2.0", assetName, assetData, sha256Hex(assetData))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "filelens")
	_ = os.WriteFile(dest, []byte("old-binary"), 0o755)
	rep, err := runWithOptions(srv.URL, dest, Options{CurrentVersion: "v0.1.0", RequireAttestation: true})
	if err != nil {
		t.Fatalf("expected upgrade success, got: %v", err)
	}
	if rep.ChecksumStatus != StatusVerified || rep.AttestationStatus != StatusVerified || rep.VersionCheck != StatusVerified {
		t.Errorf("unexpected report: %+v", rep)
	}
	if got, _ := os.ReadFile(dest); string(got) != "new-binary" {
		t.Errorf("binary not replaced: got %q", got)
	}

	// 2. Mismatched checksum fails closed without modifying binary
	badSrv := newUpgradeServer(t, "v0.2.0", assetName, assetData, strings.Repeat("0", 64))
	defer badSrv.Close()
	dest2 := filepath.Join(t.TempDir(), "filelens")
	_ = os.WriteFile(dest2, []byte("keep-old"), 0o755)
	if _, err := runWithOptions(badSrv.URL, dest2, Options{}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum failure, got: %v", err)
	}
	if got, _ := os.ReadFile(dest2); string(got) != "keep-old" {
		t.Error("binary modified despite checksum mismatch")
	}
}

func TestUpgradePrivateRepoWithToken(t *testing.T) {
	origAtt := attestationVerifier
	origVer := versionVerifier
	origTok := tokenProvider
	origAPI := apiBaseURL
	defer func() {
		attestationVerifier = origAtt
		versionVerifier = origVer
		tokenProvider = origTok
		apiBaseURL = origAPI
	}()

	assetData := newTarGzAsset(t, []byte("private-new-bin"))
	assetName := fmt.Sprintf("filelens_0.2.0_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	assetHash := sha256Hex(assetData)

	var srvURL string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/ramayac/filelens/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"tag_name":"v0.2.0","assets":[{"name":"checksums.txt","url":"%s/assets/1"},{"name":%q,"url":"%s/assets/2"}]}`, srvURL, assetName, srvURL)
	})
	mux.HandleFunc("/assets/1", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-tok" || r.Header.Get("Accept") != "application/octet-stream" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprintf(w, "%s  %s\n", assetHash, assetName)
	})
	mux.HandleFunc("/assets/2", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-tok" || r.Header.Get("Accept") != "application/octet-stream" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(assetData)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	srvURL = srv.URL

	apiBaseURL = srv.URL
	tokenProvider = func() string { return "secret-tok" }
	attestationVerifier = func(baseURL, assetPath string) (VerificationStatus, string, error) {
		return StatusUnavailable, "private repo", nil
	}
	versionVerifier = func(executablePath string) (string, error) {
		return "filelens v0.2.0", nil
	}

	dest := filepath.Join(t.TempDir(), "filelens")
	_ = os.WriteFile(dest, []byte("old-bin"), 0o755)
	rep, err := runWithOptions(srv.URL, dest, Options{CurrentVersion: "v0.1.2"})
	if err != nil {
		t.Fatalf("private repo upgrade failed: %v", err)
	}
	if rep.ChecksumStatus != StatusVerified || rep.Tag != "v0.2.0" {
		t.Errorf("unexpected report: %+v", rep)
	}
	if got, _ := os.ReadFile(dest); string(got) != "private-new-bin" {
		t.Errorf("binary not updated: got %q", got)
	}
}

func TestDowngradeAndInvalidTagRefused(t *testing.T) {
	if err := validateTag("v0.1.0"); err != nil {
		t.Errorf("valid tag rejected: %v", err)
	}
	if err := validateTag("v1;rm -rf /"); err == nil {
		t.Error("malicious tag accepted")
	}
	if err := checkNotDowngrade("v0.2.0", "v0.1.0"); err == nil {
		t.Error("downgrade should be refused")
	}
	if err := checkNotDowngrade("dev", "v0.1.0"); err != nil {
		t.Errorf("dev build should allow upgrade: %v", err)
	}
}

func TestUpgradeAlreadyAtLatestSkipsDownload(t *testing.T) {
	origTok := tokenProvider
	defer func() { tokenProvider = origTok }()
	tokenProvider = func() string { return "" }

	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v0.2.2", http.StatusFound)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("unexpected download request when already at latest version: %s", r.URL.Path)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, curVer := range []string{"0.2.2", "v0.2.2"} {
		dest := filepath.Join(t.TempDir(), "filelens")
		_ = os.WriteFile(dest, []byte("current-bin"), 0o755)

		rep, err := runWithOptions(srv.URL, dest, Options{CurrentVersion: curVer})
		if err != nil {
			t.Fatalf("expected no error when already at %s, got: %v", curVer, err)
		}
		if rep.Tag != "v0.2.2" {
			t.Errorf("expected tag v0.2.2, got %q", rep.Tag)
		}
		if rep.ChecksumStatus != StatusSkipped {
			t.Errorf("expected checksum status skipped, got %q", rep.ChecksumStatus)
		}
		if got, _ := os.ReadFile(dest); string(got) != "current-bin" {
			t.Errorf("binary should not be modified, got %q", got)
		}
	}
}

func TestDefaultVerifyAttestationAndGhOutput(t *testing.T) {
	origGH := ghAttestationVerify
	defer func() { ghAttestationVerify = origGH }()

	// 1. Non-GitHub URL returns StatusUnavailable without calling gh
	st, _, err := defaultVerifyAttestation("http://127.0.0.1:8080", "/tmp/a.tar.gz")
	if err != nil || st != StatusUnavailable {
		t.Fatalf("non-GitHub URL: got (%v, %v), want (unavailable, nil)", st, err)
	}

	// 2. gh CLI missing -> StatusUnavailable
	ghAttestationVerify = func(string) (string, bool, error) { return "", false, nil }
	st, _, err = defaultVerifyAttestation("https://github.com/ramayac/filelens", "/tmp/a.tar.gz")
	if err != nil || st != StatusUnavailable {
		t.Fatalf("gh missing: got (%v, %v), want (unavailable, nil)", st, err)
	}

	// 3. gh reports "no attestations found" -> StatusUnavailable
	ghAttestationVerify = func(string) (string, bool, error) {
		return "Error: no attestations found for subject", true, errors.New("exit 1")
	}
	st, _, err = defaultVerifyAttestation("https://github.com/ramayac/filelens", "/tmp/a.tar.gz")
	if err != nil || st != StatusUnavailable {
		t.Fatalf("no attestations: got (%v, %v), want (unavailable, nil)", st, err)
	}

	// 4. gh reports tampered/mismatched signer -> StatusFailed + error
	ghAttestationVerify = func(string) (string, bool, error) {
		return "verification failed: signer mismatch", true, errors.New("exit 1")
	}
	st, _, err = defaultVerifyAttestation("https://github.com/ramayac/filelens", "/tmp/a.tar.gz")
	if err == nil || st != StatusFailed {
		t.Fatalf("verification failure: got (%v, %v), want (failed, non-nil)", st, err)
	}

	// 5. gh succeeds -> StatusVerified
	ghAttestationVerify = func(string) (string, bool, error) { return "ok", true, nil }
	st, _, err = defaultVerifyAttestation("https://github.com/ramayac/filelens", "/tmp/a.tar.gz")
	if err != nil || st != StatusVerified {
		t.Fatalf("verified: got (%v, %v), want (verified, nil)", st, err)
	}
}

func TestDefaultTokenProviderPriority(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "tok-github")
	t.Setenv("GH_TOKEN", "tok-gh")
	if got := defaultTokenProvider(); got != "tok-github" {
		t.Errorf("expected GITHUB_TOKEN priority, got %q", got)
	}
	t.Setenv("GITHUB_TOKEN", "")
	if got := defaultTokenProvider(); got != "tok-gh" {
		t.Errorf("expected GH_TOKEN fallback, got %q", got)
	}
}

func TestExtractZipAndSwapExecutable(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "filelens.zip")
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, err := zw.Create("filelens")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("zip-binary-payload"))
	_ = zw.Close()
	if err := os.WriteFile(zipPath, zb.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	outBin := filepath.Join(dir, "extracted")
	f, err := os.OpenFile(outBin, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	err = extractZipFile(zipPath, f)
	_ = f.Close()
	if err != nil {
		t.Fatalf("extractZipFile failed: %v", err)
	}
	if got, _ := os.ReadFile(outBin); string(got) != "zip-binary-payload" {
		t.Errorf("unexpected extracted binary: %q", got)
	}

	// swapExecutable replaces destination atomically
	dest := filepath.Join(dir, "target-fl")
	_ = os.WriteFile(dest, []byte("old"), 0o755)
	if err := swapExecutable(outBin, dest); err != nil {
		t.Fatalf("swapExecutable failed: %v", err)
	}
	if got, _ := os.ReadFile(dest); string(got) != "zip-binary-payload" {
		t.Errorf("expected swapped payload, got %q", got)
	}
}

func TestUpgradeFromSourceMode(t *testing.T) {
	origTok := tokenProvider
	origSrc := sourceInstaller
	defer func() {
		tokenProvider = origTok
		sourceInstaller = origSrc
	}()
	tokenProvider = func() string { return "" }

	var installedPkg string
	sourceInstaller = func(modulePath string) error {
		installedPkg = modulePath
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/releases/tag/v0.3.0", http.StatusFound)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rep, err := runWithOptions(srv.URL, filepath.Join(t.TempDir(), "fl"), Options{
		FromSource:     true,
		CurrentVersion: "0.2.0",
	})
	if err != nil {
		t.Fatalf("from-source failed: %v", err)
	}
	if rep.Mode != "from_source" || installedPkg != modulePrefix+"@v0.3.0" {
		t.Errorf("unexpected from-source result: mode=%q pkg=%q", rep.Mode, installedPkg)
	}
}
