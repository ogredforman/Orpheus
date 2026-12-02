package setup

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ulikunitz/xz"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// releaseServer serves fake GitHub "latest release" assets, keyed by URL path.
type releaseServer struct {
	mu       sync.Mutex
	files    map[string][]byte
	fail     bool // every request returns 500
	requests int
}

func (s *releaseServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests++
	b, ok := s.files[r.URL.Path]
	switch {
	case s.fail:
		http.Error(w, "boom", http.StatusInternalServerError)
	case !ok:
		http.NotFound(w, r)
	default:
		w.Write(b)
	}
}

func (s *releaseServer) set(p string, b []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[p] = b
}

func (s *releaseServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func zipOf(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("pkg/README.txt")
	w.Write([]byte("not me"))
	w, _ = zw.Create(name)
	w.Write(body)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tarXZOf(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	tw.WriteHeader(&tar.Header{Name: "ffmpeg-x/bin/", Typeflag: tar.TypeDir, Mode: 0o755})
	tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))})
	tw.Write(body)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const dl = "/releases/latest/download/"

// newRelease serves all three tools for goos/amd64; each binary's content is "<tool>-v1".
func newRelease(t *testing.T, goos string) (*releaseServer, *httptest.Server) {
	t.Helper()
	exe := ""
	if goos == "windows" {
		exe = ".exe"
	}
	s := &releaseServer{files: map[string][]byte{}}
	yt, _ := assetFor("yt-dlp", goos, "amd64")
	ytBin := []byte("yt-dlp-v1")
	s.files["/yt-dlp/yt-dlp"+dl+yt.name] = ytBin
	s.files["/yt-dlp/yt-dlp"+dl+"SHA2-256SUMS"] = []byte(sum([]byte("other")) + "  yt-dlp_other\n" + sum(ytBin) + "  " + yt.name + "\n")

	de, _ := assetFor("deno", goos, "amd64")
	deZip := zipOf(t, "deno"+exe, []byte("deno-v1"))
	s.files["/denoland/deno"+dl+de.name] = deZip
	s.files["/denoland/deno"+dl+de.sums] = []byte(strings.ToUpper(sum(deZip)) + "\n") // hash-only file

	ff, _ := assetFor("ffmpeg", goos, "amd64")
	var ffArc []byte
	if ff.archive == ".zip" {
		ffArc = zipOf(t, "ffmpeg-x/bin/ffmpeg"+exe, []byte("ffmpeg-v1"))
	} else {
		ffArc = tarXZOf(t, "ffmpeg-x/bin/ffmpeg", []byte("ffmpeg-v1"))
	}
	s.files["/BtbN/FFmpeg-Builds"+dl+ff.name] = ffArc
	s.files["/BtbN/FFmpeg-Builds"+dl+"checksums.sha256"] = []byte(sum(ffArc) + " *" + ff.name + "\n")

	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv
}

func notOnPath(string) (string, error) { return "", errors.New("not found") }

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newInstaller(t *testing.T, srv *httptest.Server, goos string) *Installer {
	return &Installer{
		Dir: t.TempDir(), BaseURL: srv.URL, HTTP: srv.Client(), LookPath: notOnPath,
		GOOS: goos, GOARCH: "amd64", Log: quietLog(), Clock: clock.NewFake(time.Unix(0, 0)),
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEnsureDownloads(t *testing.T) {
	for _, goos := range []string{"linux", "windows"} {
		t.Run(goos, func(t *testing.T) {
			s, srv := newRelease(t, goos)
			inst := newInstaller(t, srv, goos)
			tools, err := inst.Ensure(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			for tool, p := range map[string]string{"yt-dlp": tools.YtDlp, "ffmpeg": tools.FFmpeg, "deno": tools.Deno} {
				if p != inst.binPath(tool) || !filepath.IsAbs(p) {
					t.Errorf("%s path = %q, want %q", tool, p, inst.binPath(tool))
				}
				if got := readFile(t, p); got != tool+"-v1" {
					t.Errorf("%s content = %q", tool, got)
				}
				if st, _ := os.Stat(p); runtime.GOOS != "windows" && st.Mode()&0o111 == 0 {
					t.Errorf("%s not executable: %v", tool, st.Mode())
				}
			}
			entries, _ := os.ReadDir(inst.Dir)
			if len(entries) != 3 {
				t.Errorf("tools dir has %d entries, want 3 (temp files left behind?)", len(entries))
			}

			os.WriteFile(filepath.Join(inst.Dir, "yt-dlp.123.download"), nil, 0o644) // interrupted earlier run
			n := s.count()
			if again, err := inst.Ensure(context.Background()); err != nil || again != tools {
				t.Fatalf("second Ensure = %+v, %v", again, err)
			}
			if s.count() != n {
				t.Errorf("second Ensure made %d requests, want 0", s.count()-n)
			}
			if entries, _ := os.ReadDir(inst.Dir); len(entries) != 3 {
				t.Errorf("stale download not swept: %d entries", len(entries))
			}
		})
	}
}

func TestEnsurePrefersPath(t *testing.T) {
	s, srv := newRelease(t, "linux")
	inst := newInstaller(t, srv, "linux")
	inst.LookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	tools, err := inst.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tools.FFmpeg != "/usr/bin/ffmpeg" || tools.Deno != "/usr/bin/deno" {
		t.Errorf("FFmpeg, Deno = %q, %q, want PATH copies", tools.FFmpeg, tools.Deno)
	}
	if tools.YtDlp != inst.binPath("yt-dlp") {
		t.Errorf("YtDlp = %q, want managed copy despite PATH", tools.YtDlp)
	}
	if s.count() != 2 { // sums + asset for yt-dlp only
		t.Errorf("requests = %d, want 2", s.count())
	}
}

func TestEnsureYtDlpFallsBackToPath(t *testing.T) {
	s, srv := newRelease(t, "linux")
	yt, _ := assetFor("yt-dlp", "linux", "amd64")
	s.set("/yt-dlp/yt-dlp"+dl+"SHA2-256SUMS", []byte(sum([]byte("tampered"))+"  "+yt.name+"\n"))
	inst := newInstaller(t, srv, "linux")
	inst.LookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	tools, err := inst.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if tools.YtDlp != "/usr/bin/yt-dlp" {
		t.Errorf("YtDlp = %q, want PATH copy after failed download", tools.YtDlp)
	}
	if _, err := os.Stat(inst.binPath("yt-dlp")); !os.IsNotExist(err) {
		t.Errorf("unverified yt-dlp installed: %v", err)
	}
}

func TestEnsureChecksumMismatch(t *testing.T) {
	s, srv := newRelease(t, "linux")
	ff, _ := assetFor("ffmpeg", "linux", "amd64")
	s.set("/BtbN/FFmpeg-Builds"+dl+"checksums.sha256", []byte(sum([]byte("tampered"))+"  "+ff.name+"\n"))
	inst := newInstaller(t, srv, "linux")
	_, err := inst.Ensure(context.Background())
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") || !strings.Contains(err.Error(), "deleted") {
		t.Fatalf("err = %v, want clear checksum mismatch", err)
	}
	if _, err := os.Stat(inst.binPath("ffmpeg")); !os.IsNotExist(err) {
		t.Errorf("ffmpeg installed despite mismatch: %v", err)
	}
	entries, _ := os.ReadDir(inst.Dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "ffmpeg") {
			t.Errorf("leftover file %s", e.Name())
		}
	}
}

func TestEnsureNoBuild(t *testing.T) {
	_, srv := newRelease(t, "linux")
	inst := newInstaller(t, srv, "darwin")
	inst.LookPath = func(name string) (string, error) {
		if name == "ffmpeg" {
			return "", errors.New("not found")
		}
		return "/usr/local/bin/" + name, nil
	}
	_, err := inst.Ensure(context.Background())
	if !errors.Is(err, errNoBuild) || !strings.Contains(err.Error(), "brew install ffmpeg") {
		t.Fatalf("err = %v, want Homebrew guidance", err)
	}
	if _, err := assetFor("yt-dlp", "plan9", "386"); !errors.Is(err, errNoBuild) {
		t.Errorf("plan9 err = %v", err)
	}
}

func TestFindSum(t *testing.T) {
	h1, h2 := sum([]byte("1")), sum([]byte("2"))
	tests := []struct {
		name, body, want string
	}{
		{"sha256sum format", h1 + "  a.zip\n" + h2 + "  b.zip\n", h2},
		{"binary marker", h1 + " *a.zip\n" + h2 + " *b.zip\n", h2},
		{"hash only", strings.ToUpper(h2) + "\n", h2},
		{"powershell layout", "Algorithm : SHA256\nHash      : " + strings.ToUpper(h2) + "\nPath      : C:\\x\\b.zip\n", h2},
		{"missing among many", h1 + "  a.zip\n" + h2 + "  c.zip\n", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		if got := findSum(tt.body, "b.zip"); got != tt.want {
			t.Errorf("%s: findSum = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestUpdateLoop(t *testing.T) {
	s, srv := newRelease(t, "linux")
	inst := newInstaller(t, srv, "linux")
	fc := inst.Clock.(*clock.Fake)
	tools, err := inst.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	yt, _ := assetFor("yt-dlp", "linux", "amd64")
	publish := func(v string) {
		s.set("/yt-dlp/yt-dlp"+dl+yt.name, []byte(v))
		s.set("/yt-dlp/yt-dlp"+dl+"SHA2-256SUMS", []byte(sum([]byte(v))+"  "+yt.name+"\n"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	publish("yt-dlp-v2")
	inst.UpdateLoop(ctx)
	fc.Advance(0) // startup check
	if got := readFile(t, tools.YtDlp); got != "yt-dlp-v2" {
		t.Fatalf("after startup check = %q, want v2", got)
	}

	n := s.count()
	fc.Advance(UpdateInterval) // unchanged: only the checksum is fetched
	if s.count()-n != 1 || readFile(t, tools.YtDlp) != "yt-dlp-v2" {
		t.Errorf("no-op check made %d requests", s.count()-n)
	}

	s.mu.Lock()
	s.fail = true
	s.mu.Unlock()
	fc.Advance(UpdateInterval) // failure keeps the old binary and the loop
	if got := readFile(t, tools.YtDlp); got != "yt-dlp-v2" {
		t.Errorf("after failed check = %q, want v2 kept", got)
	}

	s.mu.Lock()
	s.fail = false
	s.mu.Unlock()
	publish("yt-dlp-v3")
	fc.Advance(RetryInterval) // a failed check retries sooner
	if got := readFile(t, tools.YtDlp); got != "yt-dlp-v3" {
		t.Errorf("after recovery = %q, want v3", got)
	}

	cancel()
	n = s.count()
	fc.Advance(2 * UpdateInterval)
	if s.count() != n {
		t.Errorf("loop kept running after cancel")
	}
}

func TestEnsureCancelledSkipsPathYtDlp(t *testing.T) {
	_, srv := newRelease(t, "linux")
	inst := newInstaller(t, srv, "linux")
	inst.LookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tools, err := inst.Ensure(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if tools.YtDlp != "" {
		t.Errorf("YtDlp = %q, want no PATH fallback after cancel", tools.YtDlp)
	}
}
