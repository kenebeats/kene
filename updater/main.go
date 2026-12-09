// KENE Updater - Windows (and testable on Linux) updater for KENE AtmosRiser.
//
// Commands:
//
//	kene-updater.exe                      check + install the newest version (default)
//	kene-updater.exe check                only report if an update exists
//	kene-updater.exe prep --zip IN --url MANIFEST_URL --out OUT   (publisher tool)
//	kene-updater.exe patch --dll FILE --url MANIFEST_URL          (publisher tool)
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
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

// Set only in the self-installing build (-tags installer): the plugin zip is embedded.
var embeddedPayload []byte
var installerVersion = "0.0.0"

// Placeholder compiled into plugin v1.0.7 (51 chars, NUL terminated, no room to grow).
const placeholderURL = "https://example.invalid/KENE-AtmosRiser/latest.json"

type Manifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Notes   string `json:"notes"`
}

// ---------- version helpers ----------

func parseVersion(v string) []int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			n = 0
		}
		out = append(out, n)
	}
	return out
}

// compareVersions returns 1 if a>b, -1 if a<b, 0 if equal.
func compareVersions(a, b string) int {
	x, y := parseVersion(a), parseVersion(b)
	for len(x) < len(y) {
		x = append(x, 0)
	}
	for len(y) < len(x) {
		y = append(y, 0)
	}
	for i := range x {
		if x[i] > y[i] {
			return 1
		}
		if x[i] < y[i] {
			return -1
		}
	}
	return 0
}

// ---------- manifest / download ----------

var httpClient = &http.Client{Timeout: 5 * time.Minute}

func fetchManifest(url string, allowHTTP bool) (*Manifest, error) {
	if err := checkScheme(url, allowHTTP); err != nil {
		return nil, err
	}
	req, _ := http.NewRequest("GET", url+cacheBust(url), nil)
	req.Header.Set("User-Agent", "KENE-Updater/1.0")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("update server unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("update server answered HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("manifest is not valid JSON: %w", err)
	}
	if len(parseVersion(m.Version)) == 0 || m.Version == "" {
		return nil, errors.New("manifest has no valid version")
	}
	if !regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString(m.SHA256) {
		return nil, errors.New("manifest has no valid SHA-256")
	}
	if err := checkScheme(m.URL, allowHTTP); err != nil {
		return nil, err
	}
	return &m, nil
}

func cacheBust(u string) string {
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%st=%d", sep, time.Now().Unix())
}

func checkScheme(u string, allowHTTP bool) error {
	if strings.HasPrefix(u, "https://") || (allowHTTP && strings.HasPrefix(u, "http://")) {
		return nil
	}
	return errors.New("address is not a secure https link: " + u)
}

func download(url, dest string, wantSHA string) error {
	resp, err := httpClient.Get(url)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download server answered HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 500<<20)); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, wantSHA) {
		f.Close()
		os.Remove(dest)
		return fmt.Errorf("SHA-256 mismatch (expected %s, got %s) - file discarded", wantSHA, got)
	}
	return nil
}

// ---------- install ----------

// installZip extracts every "<something>.vst3/..." bundle found in the zip into vst3Dir.
// Existing bundles are renamed to *.bak first and restored on failure.
func installZip(zipPath, vst3Dir string) ([]string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	type item struct {
		f   *zip.File
		rel string // path starting with the bundle folder, e.g. "KENE AtmosRiser.vst3/Contents/..."
	}
	var items []item
	bundles := map[string]bool{}
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		parts := strings.Split(name, "/")
		idx := -1
		for i := 0; i < len(parts)-1; i++ { // a folder segment ending in .vst3 with something below it
			if strings.HasSuffix(strings.ToLower(parts[i]), ".vst3") {
				idx = i
				break
			}
		}
		if idx < 0 {
			continue
		}
		rel := strings.Join(parts[idx:], "/")
		items = append(items, item{f, rel})
		bundles[parts[idx]] = true
	}
	if len(items) == 0 {
		return nil, errors.New("the update package contains no .vst3 plugin folder")
	}
	if err := os.MkdirAll(vst3Dir, 0o755); err != nil {
		return nil, err
	}
	absBase, _ := filepath.Abs(vst3Dir)

	var backed [][2]string
	rollback := func() {
		for b := range bundles {
			os.RemoveAll(filepath.Join(vst3Dir, b))
		}
		for _, p := range backed {
			os.Rename(p[1], p[0])
		}
	}
	for b := range bundles {
		dst := filepath.Join(vst3Dir, b)
		if _, err := os.Stat(dst); err == nil {
			bak := dst + ".bak"
			os.RemoveAll(bak)
			if err := os.Rename(dst, bak); err != nil {
				rollback()
				return nil, fmt.Errorf("cannot replace %s (is your DAW still open?): %w", b, err)
			}
			backed = append(backed, [2]string{dst, bak})
		}
	}
	for _, it := range items {
		target := filepath.Join(vst3Dir, filepath.FromSlash(it.rel))
		abs, _ := filepath.Abs(target)
		if !strings.HasPrefix(abs, absBase+string(os.PathSeparator)) { // zip-slip guard
			rollback()
			return nil, errors.New("unsafe path in package: " + it.f.Name)
		}
		if it.f.FileInfo().IsDir() {
			os.MkdirAll(target, 0o755)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			rollback()
			return nil, err
		}
		if err := extractOne(it.f, target); err != nil {
			rollback()
			return nil, err
		}
	}
	for _, p := range backed {
		os.RemoveAll(p[1])
	}
	var names []string
	for b := range bundles {
		names = append(names, b)
	}
	return names, nil
}

func extractOne(f *zip.File, target string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(target)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, rc)
	return err
}

// ---------- publisher tools: patch URL into plugin binary ----------

// patchDLL replaces the placeholder URL inside a plugin binary. The slot is fixed
// (51 chars + NUL) so the new URL must fit; the remainder is zero padded.
func patchDLL(data []byte, newURL string) ([]byte, error) {
	if len(newURL) > len(placeholderURL) {
		return nil, fmt.Errorf("URL is %d chars, the slot only holds %d", len(newURL), len(placeholderURL))
	}
	if !strings.HasPrefix(newURL, "https://") {
		return nil, errors.New("URL must start with https://")
	}
	if bytes.Count(data, []byte(placeholderURL+"\x00")) != 1 {
		if bytes.Contains(data, []byte(newURL+"\x00")) {
			return data, nil // already patched
		}
		return nil, errors.New("placeholder update URL not found exactly once - plugin build is different")
	}
	slot := make([]byte, len(placeholderURL)+1)
	copy(slot, newURL)
	return bytes.Replace(data, []byte(placeholderURL+"\x00"), slot, 1), nil
}

// prepZip copies a release zip, patching every .vst3 binary inside.
func prepZip(in, out, url string) (int, error) {
	zr, err := zip.OpenReader(in)
	if err != nil {
		return 0, err
	}
	defer zr.Close()
	of, err := os.Create(out)
	if err != nil {
		return 0, err
	}
	defer of.Close()
	zw := zip.NewWriter(of)
	patched := 0
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return 0, err
		}
		if !f.FileInfo().IsDir() && strings.HasSuffix(strings.ToLower(f.Name), ".vst3") && bytes.Contains(data, []byte("KENE_UPDATE_URL")) {
			nd, err := patchDLL(data, url)
			if err != nil {
				return 0, fmt.Errorf("%s: %w", f.Name, err)
			}
			data = nd
			patched++
		}
		hdr := &zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: f.Modified}
		if f.FileInfo().IsDir() {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return 0, err
		}
		if _, err := w.Write(data); err != nil {
			return 0, err
		}
	}
	return patched, zw.Close()
}

// ---------- state / elevation ----------

func stateDir() string {
	if d := os.Getenv("KENE_STATE_DIR"); d != "" {
		return d
	}
	if pd := os.Getenv("ProgramData"); pd != "" {
		return filepath.Join(pd, "KENE")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".kene")
}

func readFileTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func defaultVST3Dir() string {
	if runtime.GOOS == "windows" {
		if c := os.Getenv("CommonProgramW6432"); c != "" {
			return filepath.Join(c, "VST3")
		}
		return `C:\Program Files\Common Files\VST3`
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".vst3")
}

func relaunchAsAdmin() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	exe, _ := os.Executable()
	args := []string{}
	for _, a := range append(append([]string{}, os.Args[1:]...), "--elevated") {
		args = append(args, "'"+strings.ReplaceAll(a, "'", "''")+"'")
	}
	ps := fmt.Sprintf("Start-Process -FilePath '%s' -Verb RunAs", strings.ReplaceAll(exe, "'", "''"))
	if len(args) > 0 {
		ps += " -ArgumentList " + strings.Join(args, ",")
	}
	return exec.Command("powershell", "-NoProfile", "-Command", ps).Run() == nil
}

func pause(noPause bool) {
	if noPause || runtime.GOOS != "windows" {
		return
	}
	fmt.Print("\nPress Enter to close...")
	fmt.Scanln()
}

// ---------- main ----------

func main() {
	if len(embeddedPayload) > 0 {
		os.Exit(runInstaller(os.Args[1:]))
	}
	args := os.Args[1:]
	cmd := "update"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "update", "check":
		os.Exit(runUpdate(cmd == "check", args))
	case "patch":
		fs := flag.NewFlagSet("patch", flag.ExitOnError)
		dll := fs.String("dll", "", "plugin binary")
		url := fs.String("url", "", "manifest URL")
		fs.Parse(args)
		d, err := os.ReadFile(*dll)
		fatal(err)
		nd, err := patchDLL(d, *url)
		fatal(err)
		fatal(os.WriteFile(*dll, nd, 0o644))
		fmt.Println("patched", *dll)
	case "prep":
		fs := flag.NewFlagSet("prep", flag.ExitOnError)
		in := fs.String("zip", "", "input release zip")
		out := fs.String("out", "", "output zip")
		url := fs.String("url", "", "manifest URL")
		fs.Parse(args)
		n, err := prepZip(*in, *out, *url)
		fatal(err)
		fmt.Printf("ok: %d plugin binary patched -> %s\n", n, *out)
	default:
		fmt.Println("unknown command:", cmd)
		os.Exit(2)
	}
}

func fatal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func runUpdate(checkOnly bool, args []string) int {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	manifestURL := fs.String("manifest", "", "manifest URL (default: kene-update.url next to the exe)")
	vst3Dir := fs.String("vst3-dir", defaultVST3Dir(), "VST3 folder")
	installed := fs.String("installed", "", "installed version (default: remembered)")
	allowHTTP := fs.Bool("allow-http", false, "testing only")
	noPause := fs.Bool("no-pause", false, "do not wait for Enter")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	elevated := fs.Bool("elevated", false, "internal")
	fs.Parse(args)
	defer pause(*noPause)

	fmt.Println("=== KENE Updater ===")
	if *manifestURL == "" {
		exe, _ := os.Executable()
		*manifestURL = readFileTrim(filepath.Join(filepath.Dir(exe), "kene-update.url"))
	}
	if *manifestURL == "" {
		fmt.Println("No update address configured (kene-update.url is missing).")
		return 1
	}
	sd := stateDir()
	cur := *installed
	if cur == "" {
		cur = readFileTrim(filepath.Join(sd, "installed-version.txt"))
	}
	if cur == "" {
		cur = "0.0.0"
	}
	fmt.Println("Installed version :", cur)
	m, err := fetchManifest(*manifestURL, *allowHTTP)
	if err != nil {
		fmt.Println("Could not check for updates:", err)
		return 1
	}
	fmt.Println("Latest version    :", m.Version)
	if compareVersions(m.Version, cur) <= 0 {
		fmt.Println("You are up to date.")
		return 0
	}
	if m.Notes != "" {
		fmt.Println("What's new        :", m.Notes)
	}
	if checkOnly {
		fmt.Println("UPDATE AVAILABLE")
		return 10
	}
	if !*yes && runtime.GOOS == "windows" {
		fmt.Print("Install the update now? Close your DAW first. [Y/n] ")
		var a string
		fmt.Scanln(&a)
		if strings.HasPrefix(strings.ToLower(a), "n") {
			return 0
		}
	}
	tmp, err := os.MkdirTemp("", "kene-update-")
	if err != nil {
		fmt.Println(err)
		return 1
	}
	defer os.RemoveAll(tmp)
	zp := filepath.Join(tmp, "update.zip")
	fmt.Println("Downloading...")
	if err := download(m.URL, zp, m.SHA256); err != nil {
		fmt.Println("ERROR:", err)
		return 1
	}
	if strings.HasSuffix(strings.ToLower(m.URL), ".exe") {
		exe := filepath.Join(tmp, "KENE_Setup.exe")
		os.Rename(zp, exe)
		os.Chmod(exe, 0o755)
		fmt.Println("Checksum OK. Starting the installer...")
		c := exec.Command(exe, "--vst3-dir", *vst3Dir)
		if *noPause {
			c.Args = append(c.Args, "--no-pause")
		}
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			fmt.Println("ERROR: installer failed:", err)
			return 1
		}
		return 0
	}
	fmt.Println("Checksum OK. Installing to", *vst3Dir)
	names, err := installZip(zp, *vst3Dir)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || strings.Contains(strings.ToLower(err.Error()), "access is denied") {
			fmt.Println("Administrator permission needed - asking Windows...")
			if !*elevated && relaunchAsAdmin() {
				return 0
			}
		}
		fmt.Println("ERROR:", err)
		return 1
	}
	os.MkdirAll(sd, 0o755)
	os.WriteFile(filepath.Join(sd, "installed-version.txt"), []byte(m.Version), 0o644)
	fmt.Printf("Done! Installed %s v%s. Restart your DAW (rescan plugins if needed).\n", strings.Join(names, ", "), m.Version)
	return 0
}

// runInstaller is the self-installing build: embedded plugin zip -> VST3 folder.
func runInstaller(args []string) int {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	vst3Dir := fs.String("vst3-dir", defaultVST3Dir(), "VST3 folder")
	noPause := fs.Bool("no-pause", false, "do not wait for Enter")
	elevated := fs.Bool("elevated", false, "internal")
	fs.Parse(args)
	defer pause(*noPause)

	fmt.Printf("=== KENE AtmosRiser v%s - Setup ===\n", installerVersion)
	tmp, err := os.MkdirTemp("", "kene-setup-")
	if err != nil {
		fmt.Println("ERROR:", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	zp := filepath.Join(tmp, "plugin.zip")
	if err := os.WriteFile(zp, embeddedPayload, 0o644); err != nil {
		fmt.Println("ERROR:", err)
		return 1
	}
	for attempt := 1; ; attempt++ {
		names, err := installZip(zp, *vst3Dir)
		if err == nil {
			sd := stateDir()
			os.MkdirAll(sd, 0o755)
			os.WriteFile(filepath.Join(sd, "installed-version.txt"), []byte(installerVersion), 0o644)
			fmt.Printf("Done! Installed %s v%s into %s\nNow (re)start your DAW.\n", strings.Join(names, ", "), installerVersion, *vst3Dir)
			return 0
		}
		low := strings.ToLower(err.Error())
		if !*elevated && (errors.Is(err, os.ErrPermission) || strings.Contains(low, "access is denied")) && relaunchAsAdmin() {
			fmt.Println("Administrator permission needed - continuing in an elevated window.")
			return 0
		}
		fmt.Println("Could not install:", err)
		if *noPause || attempt >= 5 {
			return 1
		}
		fmt.Print("Close FL Studio / your DAW completely, then press Enter to try again...")
		fmt.Scanln()
	}
}
