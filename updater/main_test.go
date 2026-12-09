package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{{"1.0.8", "1.0.7", 1}, {"1.0.7", "1.0.7", 0}, {"1.0.7", "1.0.10", -1}, {"v2.0", "1.9.9", 1}, {"1.0", "1.0.0", 0}, {"1.1.0-beta", "1.0.9", 1}}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s = %d want %d", c.a, c.b, got, c.want)
		}
	}
}

func fakeDLL() []byte {
	return []byte("junkKENE_UPDATE_URL\x00" + placeholderURL + "\x00.invalid\x00tail")
}

func TestPatchDLL(t *testing.T) {
	url := "https://user.github.io/kene/latest.json"
	out, err := patchDLL(fakeDLL(), url)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(fakeDLL()) {
		t.Fatal("size changed")
	}
	if !bytes.Contains(out, []byte(url+"\x00")) || !bytes.HasSuffix(out, []byte(".invalid\x00tail")) {
		t.Fatal("patch wrong")
	}
	if _, err := patchDLL(out, url); err != nil { // idempotent
		t.Fatal("repatch should be ok", err)
	}
	if _, err := patchDLL(fakeDLL(), "https://"+strings.Repeat("a", 60)); err == nil {
		t.Fatal("too long URL must fail")
	}
	if _, err := patchDLL(fakeDLL(), "http://x.io/a.json"); err == nil {
		t.Fatal("http must fail")
	}
}

func makeZip(t *testing.T, path string, files map[string][]byte) {
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	for n, d := range files {
		w, _ := zw.Create(n)
		w.Write(d)
	}
	zw.Close()
	f.Close()
}

func TestInstallZipAndSlip(t *testing.T) {
	d := t.TempDir()
	zp := filepath.Join(d, "a.zip")
	makeZip(t, zp, map[string][]byte{
		"KENE AtmosRiser VST3/KENE AtmosRiser.vst3/Contents/x86_64-win/KENE AtmosRiser.vst3": []byte("v2"),
		"KENE AtmosRiser VST3/KURULUM.txt":                                                   []byte("x"),
	})
	dst := filepath.Join(d, "VST3")
	old := filepath.Join(dst, "KENE AtmosRiser.vst3", "Contents")
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "old.txt"), []byte("old"), 0o644)
	if _, err := installZip(zp, dst); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dst, "KENE AtmosRiser.vst3", "Contents", "x86_64-win", "KENE AtmosRiser.vst3"))
	if string(b) != "v2" {
		t.Fatal("not installed")
	}
	if _, err := os.Stat(filepath.Join(old, "old.txt")); err == nil {
		t.Fatal("old files must be gone")
	}
	if _, err := os.Stat(filepath.Join(dst, "KENE AtmosRiser.vst3.bak")); err == nil {
		t.Fatal("backup should be cleaned")
	}
	evil := filepath.Join(d, "evil.zip")
	makeZip(t, evil, map[string][]byte{"x.vst3/../../escape.txt": []byte("e")})
	if _, err := installZip(evil, filepath.Join(d, "V2")); err == nil {
		if _, e := os.Stat(filepath.Join(d, "escape.txt")); e == nil {
			t.Fatal("zip slip!")
		}
	}
}

func TestEndToEndUpdate(t *testing.T) {
	d := t.TempDir()
	zp := filepath.Join(d, "rel.zip")
	makeZip(t, zp, map[string][]byte{"P/KENE AtmosRiser.vst3/Contents/x86_64-win/KENE AtmosRiser.vst3": []byte("NEWBIN")})
	zb, _ := os.ReadFile(zp)
	sum := sha256.Sum256(zb)
	var srv *httptest.Server
	mux := http.NewServeMux()
	bad := false
	mux.HandleFunc("/latest.json", func(w http.ResponseWriter, r *http.Request) {
		s := hex.EncodeToString(sum[:])
		if bad {
			s = strings.Repeat("0", 64)
		}
		json.NewEncoder(w).Encode(Manifest{Version: "1.0.8", URL: srv.URL + "/rel.zip", SHA256: s, Notes: "n"})
	})
	mux.HandleFunc("/rel.zip", func(w http.ResponseWriter, r *http.Request) { w.Write(zb) })
	srv = httptest.NewServer(mux)
	defer srv.Close()

	t.Setenv("KENE_STATE_DIR", filepath.Join(d, "state"))
	dst := filepath.Join(d, "VST3")
	args := []string{"--manifest", srv.URL + "/latest.json", "--vst3-dir", dst, "--allow-http", "--no-pause", "--yes", "--installed", "1.0.7"}
	if rc := runUpdate(true, args); rc != 10 {
		t.Fatalf("check rc=%d want 10", rc)
	}
	bad = true
	if rc := runUpdate(false, args); rc == 0 {
		t.Fatal("bad checksum must fail")
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("nothing must be installed on bad checksum")
	}
	bad = false
	if rc := runUpdate(false, args); rc != 0 {
		t.Fatalf("update rc=%d", rc)
	}
	b, _ := os.ReadFile(filepath.Join(dst, "KENE AtmosRiser.vst3", "Contents", "x86_64-win", "KENE AtmosRiser.vst3"))
	if string(b) != "NEWBIN" {
		t.Fatal("binary not installed")
	}
	if v := readFileTrim(filepath.Join(d, "state", "installed-version.txt")); v != "1.0.8" {
		t.Fatalf("state %q", v)
	}
	// now up to date
	args[len(args)-1] = "1.0.8"
	if rc := runUpdate(true, args); rc != 0 {
		t.Fatalf("uptodate rc=%d", rc)
	}
}
