// Package upgrade implements fail-closed self-upgrade with SHA-256 checksum
// verification, optional build provenance attestation checks, streamed size-bounded
// archive extraction, atomic replacement, and explicit --from-source installation.
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var upgradeHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
}

var latestTagHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

const (
	modulePrefix    = "github.com/ramayac/filelens/cmd/filelens"
	attestationRepo = "ramayac/filelens"
	signerWorkflow  = "ramayac/filelens/.github/workflows/release.yml"
)

var (
	maxDownloadSize  = int64(50 << 20)  // 50 MiB compressed
	maxExtractedSize = int64(100 << 20) // 100 MiB expanded
	repoURL          = "https://github.com/ramayac/filelens"
	apiBaseURL       = "https://api.github.com"
)

// tokenProvider resolves a GitHub token for private repository releases
// (GITHUB_TOKEN -> GH_TOKEN -> `gh auth token`). Injectable for tests.
var tokenProvider = defaultTokenProvider

func defaultTokenProvider() string {
	if t := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	if t := strings.TrimSpace(os.Getenv("GH_TOKEN")); t != "" {
		return t
	}
	if ghPath, err := exec.LookPath("gh"); err == nil {
		if out, err := exec.Command(ghPath, "auth", "token").Output(); err == nil { // #nosec G204 -- fixed gh binary and args
			return strings.TrimSpace(string(out))
		}
	}
	return ""
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"assets"`
}

var versionVerifier = func(executablePath string) (string, error) {
	out, err := exec.Command(executablePath, "--version").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

var sourceInstaller = func(modulePath string) error {
	gobin, err := exec.LookPath("go")
	if err != nil {
		return fmt.Errorf("go not found in PATH; install Go or download a release binary from GitHub")
	}
	cmd := exec.Command(gobin, "install", modulePath) // #nosec G204 -- fixed go binary with constant module path
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	fmt.Fprintf(os.Stderr, "running: go install %s\n", modulePath)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("from-source install failed: %w", err)
	}
	fmt.Fprintln(os.Stderr, "from-source install complete")
	return nil
}

// Options configures upgrade behavior.
type Options struct {
	FromSource         bool
	RequireAttestation bool
	CurrentVersion     string
}

// RunWithOptions executes the fail-closed self-upgrade flow and returns a VerificationReport.
func RunWithOptions(opts Options) (*VerificationReport, error) {
	executablePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("failed to locate running executable: %w", err)
	}
	// Resolve symlinks (e.g., when invoked via /usr/bin/fl -> /usr/bin/filelens).
	if resolved, err := filepath.EvalSymlinks(executablePath); err == nil {
		executablePath = resolved
	}
	return runWithOptions(repoURL, executablePath, opts)
}

func runWithOptions(baseURL, executablePath string, opts Options) (*VerificationReport, error) {
	report := &VerificationReport{
		Mode:              "release_binary",
		ChecksumStatus:    StatusSkipped,
		AttestationStatus: StatusSkipped,
		VersionCheck:      StatusSkipped,
	}

	fmt.Fprintf(os.Stderr, "checking for latest release at %s...\n", baseURL)
	token := tokenProvider()
	var (
		tag       string
		apiAssets map[string]string
		err       error
	)
	if token != "" && strings.HasPrefix(baseURL, "https://github.com/") {
		tag, apiAssets, err = getLatestReleaseAPI(apiBaseURL, attestationRepo, token)
	} else if token != "" && baseURL == apiBaseURL {
		tag, apiAssets, err = getLatestReleaseAPI(apiBaseURL, attestationRepo, token)
	} else {
		tag, err = getLatestTag(baseURL)
	}
	if err != nil {
		hint := "no silent fallback; use --from-source to build with go install"
		if token == "" && strings.Contains(err.Error(), "404") {
			hint = "if this is a private repo, set GITHUB_TOKEN / GH_TOKEN or run `gh auth login`"
		}
		return report, fmt.Errorf("upgrade failed: could not resolve latest release tag: %w (%s)", err, hint)
	}
	report.Tag = tag
	fmt.Fprintf(os.Stderr, "latest release version is %s\n", tag)
	if err := checkNotDowngrade(opts.CurrentVersion, tag); err != nil {
		return report, fmt.Errorf("upgrade refused: %w", err)
	}
	if isAlreadyUpToDate(opts.CurrentVersion, tag) {
		fmt.Fprintf(os.Stderr, "already at latest version %s; no upgrade needed\n", tag)
		return report, nil
	}

	if opts.FromSource {
		report.Mode = "from_source"
		if err := sourceInstaller(modulePrefix + "@" + tag); err != nil {
			return report, err
		}
		return report, nil
	}

	checksumsURL := fmt.Sprintf("%s/releases/download/%s/checksums.txt", baseURL, tag)
	checksumsToken := ""
	if apiURL, ok := apiAssets["checksums.txt"]; ok {
		checksumsURL = apiURL
		checksumsToken = token
	}
	fmt.Fprintf(os.Stderr, "fetching checksums from %s...\n", checksumsURL)
	checksumsData, err := downloadBytes(checksumsURL, checksumsToken)
	if err != nil {
		return report, fmt.Errorf("upgrade failed: could not download checksums.txt: %w (use --from-source to build from tag %s)", err, tag)
	}

	assetName, expectedHash, err := matchAssetInChecksums(string(checksumsData), runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return report, fmt.Errorf("upgrade failed: %w (use --from-source to build from tag %s)", err, tag)
	}
	report.Asset = assetName
	report.ChecksumExpected = expectedHash
	fmt.Fprintf(os.Stderr, "matched release asset: %s (expected sha256: %s)\n", assetName, expectedHash)

	assetURL := fmt.Sprintf("%s/releases/download/%s/%s", baseURL, tag, assetName)
	assetToken := ""
	if apiURL, ok := apiAssets[assetName]; ok {
		assetURL = apiURL
		assetToken = token
	}
	fmt.Fprintf(os.Stderr, "downloading asset from %s...\n", assetURL)
	tmpAsset, computedHash, err := downloadToTempFile(assetURL, assetToken)
	if err != nil {
		return report, fmt.Errorf("upgrade failed: could not download release asset %s: %w", assetName, err)
	}
	defer func() { _ = os.Remove(tmpAsset) }()
	report.ChecksumComputed = computedHash

	if !strings.EqualFold(computedHash, expectedHash) {
		report.ChecksumStatus = StatusFailed
		return report, fmt.Errorf("checksum validation failed for %s: computed %s, expected %s", assetName, computedHash, expectedHash)
	}
	report.ChecksumStatus = StatusVerified
	fmt.Fprintln(os.Stderr, "checksum validation succeeded")

	attStatus, attDetail, attErr := attestationVerifier(baseURL, tmpAsset)
	report.AttestationStatus = attStatus
	report.AttestationDetail = attDetail
	if attErr != nil || attStatus == StatusFailed {
		return report, fmt.Errorf("provenance attestation verification failed for %s: %v", assetName, attErr)
	}
	if opts.RequireAttestation && attStatus != StatusVerified {
		return report, fmt.Errorf("provenance attestation required but unavailable for %s: %s", assetName, attDetail)
	}
	fmt.Fprintf(os.Stderr, "provenance attestation: %s (%s)\n", attStatus, attDetail)

	stagePath, err := extractBinaryToStage(tmpAsset, assetName, filepath.Dir(executablePath))
	if err != nil {
		return report, fmt.Errorf("failed to extract binary: %w", err)
	}
	defer func() { _ = os.Remove(stagePath) }()

	if err := swapExecutable(stagePath, executablePath); err != nil {
		return report, fmt.Errorf("failed to replace executable: %w", err)
	}

	verOut, verErr := versionVerifier(executablePath)
	if verErr != nil {
		report.VersionCheck = StatusFailed
		return report, fmt.Errorf("replacement binary failed version check: %w", verErr)
	}
	report.VersionCheck = StatusVerified
	report.InstalledVersion = verOut
	fmt.Fprintf(os.Stderr, "upgraded to %s\n", verOut)
	return report, nil
}

func getLatestReleaseAPI(apiBase, repo, token string) (string, map[string]string, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", strings.TrimRight(apiBase, "/"), repo)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "filelens-upgrade")

	resp, err := upgradeHTTPClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("GitHub API status: %d", resp.StatusCode)
	}

	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rel); err != nil {
		return "", nil, err
	}
	tag := strings.TrimSpace(rel.TagName)
	if err := validateTag(tag); err != nil {
		return "", nil, err
	}
	assets := make(map[string]string, len(rel.Assets))
	for _, a := range rel.Assets {
		assets[a.Name] = a.URL
	}
	return tag, assets, nil
}

func getLatestTag(baseURL string) (string, error) {
	resp, err := latestTagHTTPClient.Get(baseURL + "/releases/latest")
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusMovedPermanently {
		return "", fmt.Errorf("unexpected status fetching latest redirect: %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("missing Location header in redirect")
	}
	parts := strings.Split(loc, "/tag/")
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return "", fmt.Errorf("unexpected redirect location format: %s", loc)
	}
	tag := strings.TrimSpace(parts[1])
	if err := validateTag(tag); err != nil {
		return "", err
	}
	return tag, nil
}

var tagPattern = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)([-+.][0-9A-Za-z.-]+)?$`)

const maxTagLength = 64

type semver struct {
	major, minor, patch uint64
	pre                 bool
}

func validateTag(tag string) error {
	if len(tag) > maxTagLength || !tagPattern.MatchString(tag) {
		return fmt.Errorf("invalid release tag %q (expected vMAJOR.MINOR.PATCH)", truncate(tag, 40))
	}
	if _, ok := parseSemver(tag); !ok {
		return fmt.Errorf("invalid release tag %q (version number too large)", truncate(tag, 40))
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func parseSemver(v string) (semver, bool) {
	m := tagPattern.FindStringSubmatch(v)
	if m == nil || len(v) > maxTagLength {
		return semver{}, false
	}
	var nums [3]uint64
	for i := range nums {
		n, err := strconv.ParseUint(m[i+1], 10, 64)
		if err != nil {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{nums[0], nums[1], nums[2], m[4] != ""}, true
}

var buildSuffix = regexp.MustCompile(`-[0-9a-f]{7,40}-[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]+Z$`)

func (a semver) less(b semver) bool {
	switch {
	case a.major != b.major:
		return a.major < b.major
	case a.minor != b.minor:
		return a.minor < b.minor
	case a.patch != b.patch:
		return a.patch < b.patch
	}
	return a.pre && !b.pre
}

func isAlreadyUpToDate(current, tag string) bool {
	if strings.Contains(current, "dirty") {
		return false
	}
	cur, ok1 := parseSemver(buildSuffix.ReplaceAllString(current, ""))
	latest, ok2 := parseSemver(tag)
	return ok1 && ok2 && cur == latest
}

func checkNotDowngrade(current, tag string) error {
	if strings.Contains(current, "dirty") {
		return nil
	}
	cur, ok := parseSemver(buildSuffix.ReplaceAllString(current, ""))
	if !ok {
		return nil
	}
	latest, ok := parseSemver(tag)
	if !ok {
		return nil
	}
	if latest.less(cur) {
		return fmt.Errorf("latest release %s is lower than the running version %s (downgrade refused)", tag, current)
	}
	return nil
}

func newAssetRequest(url, token string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "filelens-upgrade")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/octet-stream")
	}
	return req, nil
}

func downloadBytes(url, token string) ([]byte, error) {
	req, err := newAssetRequest(url, token)
	if err != nil {
		return nil, err
	}
	resp, err := upgradeHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status: %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownloadSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxDownloadSize {
		return nil, fmt.Errorf("download exceeds %d bytes", maxDownloadSize)
	}
	return data, nil
}

func downloadToTempFile(url, token string) (tmpPath string, sha256Hex string, err error) {
	req, err := newAssetRequest(url, token)
	if err != nil {
		return "", "", err
	}
	resp, err := upgradeHTTPClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("status: %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp("", "filelens-asset-*")
	if err != nil {
		return "", "", err
	}
	tmpPath = tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxDownloadSize+1))
	if err != nil {
		return "", "", err
	}
	if n > maxDownloadSize {
		return "", "", fmt.Errorf("download exceeds %d bytes", maxDownloadSize)
	}
	if err := tmp.Sync(); err != nil {
		return "", "", err
	}
	cleanup = false
	return tmpPath, hex.EncodeToString(h.Sum(nil)), nil
}

func matchAssetInChecksums(checksumsContent, goos, goarch string) (string, string, error) {
	for _, line := range strings.Split(checksumsContent, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		hash := parts[0]
		filename := strings.TrimPrefix(parts[1], "*")
		if matchAsset(filename, goos, goarch) {
			return filename, hash, nil
		}
	}
	return "", "", fmt.Errorf("no matching asset found in checksums.txt for %s/%s", goos, goarch)
}

func matchAsset(filename, goos, goarch string) bool {
	if !strings.Contains(filename, "filelens") {
		return false
	}
	if !strings.HasSuffix(filename, ".tar.gz") && !strings.HasSuffix(filename, ".zip") {
		return false
	}
	osP1, osP2 := "_"+goos+"_", "_"+goos+"."
	if !strings.Contains(filename, osP1) && !strings.Contains(filename, osP2) {
		return false
	}
	archP1, archP2 := "_"+goarch+"_", "_"+goarch+"."
	if !strings.Contains(filename, archP1) && !strings.Contains(filename, archP2) {
		return false
	}
	return true
}

func validateArchiveEntryPath(entryName string) error {
	if entryName == "" {
		return fmt.Errorf("empty archive entry name")
	}
	if strings.ContainsRune(entryName, '\x00') {
		return fmt.Errorf("unsafe archive entry path (NUL byte): %q", entryName)
	}
	norm := strings.ReplaceAll(entryName, `\`, "/")
	if strings.HasPrefix(norm, "/") || filepath.IsAbs(entryName) {
		return fmt.Errorf("unsafe absolute archive entry path: %q", entryName)
	}
	if len(norm) >= 2 && norm[1] == ':' {
		return fmt.Errorf("unsafe drive-prefixed archive entry path: %q", entryName)
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return fmt.Errorf("unsafe traversal in archive entry path: %q", entryName)
		}
	}
	return nil
}

func extractBinaryToStage(assetPath, assetName, stageDir string) (string, error) {
	tmpStage, err := os.CreateTemp(stageDir, "filelens-stage-*")
	if err != nil {
		return "", err
	}
	stagePath := tmpStage.Name()
	cleanup := true
	defer func() {
		_ = tmpStage.Close()
		if cleanup {
			_ = os.Remove(stagePath)
		}
	}()

	var extractErr error
	switch {
	case strings.HasSuffix(assetName, ".tar.gz") || strings.HasSuffix(assetName, ".tgz"):
		extractErr = extractTarGzFile(assetPath, tmpStage)
	case strings.HasSuffix(assetName, ".zip"):
		extractErr = extractZipFile(assetPath, tmpStage)
	default:
		f, err := os.Open(assetPath)
		if err != nil {
			return "", err
		}
		_, extractErr = copyBounded(tmpStage, f, maxExtractedSize)
		_ = f.Close()
	}
	if extractErr != nil {
		return "", extractErr
	}
	if err := tmpStage.Sync(); err != nil {
		return "", err
	}
	if err := tmpStage.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(stagePath, 0o755); err != nil { // #nosec G302 -- installed CLI executable requires 0755
		return "", err
	}
	cleanup = false
	return stagePath, nil
}

func extractTarGzFile(archivePath string, dst io.Writer) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	found := false
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if err := validateArchiveEntryPath(header.Name); err != nil {
			return err
		}
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			return fmt.Errorf("unsafe link entry in archive: %q", header.Name)
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != 0 {
			continue
		}
		base := filepath.Base(strings.ReplaceAll(header.Name, `\`, "/"))
		if base == "filelens" || base == "filelens.exe" {
			if _, err := copyBounded(dst, tr, maxExtractedSize); err != nil {
				return err
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("binary not found in tar.gz archive")
	}
	return nil
}

func extractZipFile(archivePath string, dst io.Writer) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()

	found := false
	for _, zf := range zr.File {
		if err := validateArchiveEntryPath(zf.Name); err != nil {
			return err
		}
		if zf.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe symlink entry in zip archive: %q", zf.Name)
		}
		if zf.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(strings.ReplaceAll(zf.Name, `\`, "/"))
		if (base == "filelens" || base == "filelens.exe") && !found {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			_, cerr := copyBounded(dst, rc, maxExtractedSize)
			_ = rc.Close()
			if cerr != nil {
				return cerr
			}
			found = true
		}
	}
	if !found {
		return fmt.Errorf("binary not found in zip archive")
	}
	return nil
}

func copyBounded(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, limit+1))
	if err != nil {
		return n, err
	}
	if n > limit {
		return n, fmt.Errorf("extracted binary exceeds maximum size (%d bytes)", limit)
	}
	return n, nil
}

func swapExecutable(stagePath, executablePath string) error {
	if runtime.GOOS == "windows" {
		oldPath := executablePath + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(executablePath, oldPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to move running executable on Windows: %w", err)
		}
		defer func() { _ = os.Remove(oldPath) }()
	}
	return os.Rename(stagePath, executablePath)
}
