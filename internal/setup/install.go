package setup

import (
	"archive/tar"
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ulikunitz/xz"

	"github.com/ogredforman/Orpheus/internal/clock"
)

// UpdateInterval is how often UpdateLoop checks for a new yt-dlp (SPEC §7.5 step 4);
// RetryInterval is the wait after a failed check.
const (
	UpdateInterval = 24 * time.Hour
	RetryInterval  = time.Hour
)

// Installer is the real ToolInstaller. It prefers ffmpeg and Deno on PATH and otherwise
// downloads checksum-verified release builds into Dir; yt-dlp always comes from Dir so
// UpdateLoop can keep it current (SPEC §7.5 steps 3–4, §9 Supply chain).
// Zero-value fields other than Dir get working defaults.
type Installer struct {
	Dir      string                       // tools dir; created if missing
	HTTP     *http.Client                 // default: a client with a 15 min timeout
	BaseURL  string                       // default "https://github.com"; tests point it at httptest
	Clock    clock.Clock                  // default clock.Real()
	Log      *slog.Logger                 // default slog.Default()
	LookPath func(string) (string, error) // default exec.LookPath
	GOOS     string                       // default runtime.GOOS
	GOARCH   string                       // default runtime.GOARCH
}

var _ ToolInstaller = (*Installer)(nil)

// asset is one downloadable tool build for a platform.
type asset struct {
	tool    string // "yt-dlp", "ffmpeg", "deno": PATH name and installed file name (plus .exe)
	repo    string // GitHub owner/name
	name    string // release asset file name
	sums    string // release asset holding its SHA-256
	archive string // "", ".zip", or ".tar.xz"
}

// errNoBuild means there is no downloadable build for this platform; the user installs it.
var errNoBuild = errors.New("no download available for this platform")

// assetFor picks the release asset for tool on goos/goarch.
func assetFor(tool, goos, goarch string) (asset, error) {
	plat := goos + "/" + goarch
	switch tool {
	case "yt-dlp":
		name := map[string]string{
			"windows/amd64": "yt-dlp.exe",
			"windows/arm64": "yt-dlp_arm64.exe",
			"linux/amd64":   "yt-dlp_linux",
			"linux/arm64":   "yt-dlp_linux_aarch64",
			"darwin/amd64":  "yt-dlp_macos",
			"darwin/arm64":  "yt-dlp_macos",
		}[plat]
		if name == "" {
			break
		}
		return asset{tool: tool, repo: "yt-dlp/yt-dlp", name: name, sums: "SHA2-256SUMS"}, nil
	case "deno":
		triple := map[string]string{
			"windows/amd64": "x86_64-pc-windows-msvc",
			"windows/arm64": "x86_64-pc-windows-msvc", // runs under Windows' x64 emulation
			"linux/amd64":   "x86_64-unknown-linux-gnu",
			"linux/arm64":   "aarch64-unknown-linux-gnu",
			"darwin/amd64":  "x86_64-apple-darwin",
			"darwin/arm64":  "aarch64-apple-darwin",
		}[plat]
		if triple == "" {
			break
		}
		name := "deno-" + triple + ".zip"
		return asset{tool: tool, repo: "denoland/deno", name: name, sums: name + ".sha256sum", archive: ".zip"}, nil
	case "ffmpeg":
		build := map[string]string{
			"windows/amd64": "win64-gpl",
			"windows/arm64": "winarm64-gpl",
			"linux/amd64":   "linux64-gpl",
			"linux/arm64":   "linuxarm64-gpl",
		}[plat]
		if build == "" {
			break
		}
		ext := ".tar.xz" // BtbN ships Linux builds only as .tar.xz
		if goos == "windows" {
			ext = ".zip"
		}
		return asset{tool: tool, repo: "BtbN/FFmpeg-Builds", name: "ffmpeg-master-latest-" + build + ext, sums: "checksums.sha256", archive: ext}, nil
	}
	if tool == "ffmpeg" && goos == "darwin" {
		return asset{}, fmt.Errorf("ffmpeg: %w; install it with Homebrew (brew install ffmpeg) and restart Orpheus", errNoBuild)
	}
	return asset{}, fmt.Errorf("%s: %w (%s); install it yourself and make sure it is on PATH", tool, errNoBuild, plat)
}

func (i *Installer) defaults() {
	if i.HTTP == nil {
		i.HTTP = &http.Client{Timeout: 15 * time.Minute} // a stalled download must not hang startup or the update loop
	}
	if i.BaseURL == "" {
		i.BaseURL = "https://github.com"
	}
	if i.Clock == nil {
		i.Clock = clock.Real()
	}
	if i.Log == nil {
		i.Log = slog.Default()
	}
	if i.LookPath == nil {
		i.LookPath = exec.LookPath
	}
	if i.GOOS == "" {
		i.GOOS = runtime.GOOS
	}
	if i.GOARCH == "" {
		i.GOARCH = runtime.GOARCH
	}
}

// binPath is where tool lives inside Dir.
func (i *Installer) binPath(tool string) string {
	if i.GOOS == "windows" {
		tool += ".exe"
	}
	return filepath.Join(i.Dir, tool)
}

// Ensure returns paths to yt-dlp, ffmpeg, and Deno: ffmpeg and Deno from PATH if present,
// else from Dir, downloading and verifying any that are missing. yt-dlp always comes from
// Dir (YouTube breaks old yt-dlp often, and only that copy is updated); a PATH yt-dlp is
// used only when that download fails.
func (i *Installer) Ensure(ctx context.Context) (Tools, error) {
	i.defaults()
	dir, err := filepath.Abs(i.Dir)
	if err != nil {
		return Tools{}, fmt.Errorf("tools dir: %w", err)
	}
	i.Dir = dir
	if err := os.MkdirAll(i.Dir, 0o755); err != nil {
		return Tools{}, fmt.Errorf("create tools dir: %w", err)
	}
	// Leftovers from an interrupted download or a swapped-out running binary.
	for _, pat := range []string{"*.download", "*.extract", "*.old"} {
		old, _ := filepath.Glob(filepath.Join(i.Dir, pat))
		for _, f := range old {
			os.Remove(f)
		}
	}
	var t Tools
	for _, x := range []struct {
		tool string
		dst  *string
	}{{"yt-dlp", &t.YtDlp}, {"ffmpeg", &t.FFmpeg}, {"deno", &t.Deno}} {
		p, err := i.ensureOne(ctx, x.tool)
		if err != nil {
			return Tools{}, err
		}
		*x.dst = p
	}
	return t, nil
}

func (i *Installer) ensureOne(ctx context.Context, tool string) (string, error) {
	if tool != "yt-dlp" {
		if p, err := i.LookPath(tool); err == nil {
			return p, nil
		}
	}
	p, err := i.ensureManaged(ctx, tool)
	if err != nil && tool == "yt-dlp" && ctx.Err() == nil { // a cancelled download is not a failed one
		if pp, lerr := i.LookPath(tool); lerr == nil {
			i.Log.Warn("could not download yt-dlp; using the copy on PATH, which Orpheus won't update", "err", err, "path", pp)
			return pp, nil
		}
	}
	return p, err
}

// ensureManaged returns tool's path in Dir, downloading and verifying it if missing.
func (i *Installer) ensureManaged(ctx context.Context, tool string) (string, error) {
	dst := i.binPath(tool)
	if st, err := os.Stat(dst); err == nil && st.Mode().IsRegular() {
		return dst, nil // only verified downloads are ever renamed into place
	}
	a, err := assetFor(tool, i.GOOS, i.GOARCH)
	if err != nil {
		return "", err
	}
	i.Log.Info("downloading helper tool", "tool", tool, "asset", a.name)
	want, err := i.publishedSum(ctx, a)
	if err != nil {
		return "", err
	}
	if err := i.install(ctx, a, want, dst); err != nil {
		return "", err
	}
	return dst, nil
}

func (i *Installer) url(a asset, file string) string {
	return i.BaseURL + "/" + a.repo + "/releases/latest/download/" + file
}

func (i *Installer) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := i.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return resp.Body, nil
}

// publishedSum fetches the release's SHA-256 for a.name.
func (i *Installer) publishedSum(ctx context.Context, a asset) (string, error) {
	body, err := i.get(ctx, i.url(a, a.sums))
	if err != nil {
		return "", fmt.Errorf("%s: fetch checksum: %w", a.tool, err)
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("%s: fetch checksum: %w", a.tool, err)
	}
	sum := findSum(string(b), a.name)
	if sum == "" {
		return "", fmt.Errorf("%s: no checksum for %s in %s", a.tool, a.name, a.sums)
	}
	return sum, nil
}

// findSum returns the SHA-256 listed for name in a checksum file: the hash on name's line,
// or the only hash in a single-asset file (whatever its layout).
func findSum(body, name string) string {
	var hashes []string
	for _, line := range strings.Split(body, "\n") {
		var h string
		named := false
		for _, f := range strings.Fields(line) {
			if isSHA256(f) {
				h = strings.ToLower(f)
			} else if strings.TrimPrefix(f, "*") == name || path.Base(f) == name {
				named = true
			}
		}
		if h == "" {
			continue
		}
		if named {
			return h
		}
		hashes = append(hashes, h)
	}
	if len(hashes) == 1 {
		return hashes[0]
	}
	return ""
}

func isSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// install downloads a, checks it against want, extracts the binary if needed, and
// atomically puts it at dst. Nothing reaches dst unless the checksum matched.
func (i *Installer) install(ctx context.Context, a asset, want, dst string) error {
	dl, err := os.CreateTemp(i.Dir, a.tool+".*.download")
	if err != nil {
		return fmt.Errorf("%s: %w", a.tool, err)
	}
	defer os.Remove(dl.Name())
	defer dl.Close()

	body, err := i.get(ctx, i.url(a, a.name))
	if err != nil {
		return fmt.Errorf("%s: download: %w", a.tool, err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(dl, h), body)
	body.Close()
	if err != nil {
		return fmt.Errorf("%s: download: %w", a.tool, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("%s: checksum mismatch for %s (got %s, published %s), so the download was deleted. It was corrupted, changed by a release published mid-download, or tampered with. Try again later, or install %s yourself and put it on PATH",
			a.tool, a.name, got, want, a.tool)
	}

	bin := dl
	if a.archive != "" {
		out, err := os.CreateTemp(i.Dir, a.tool+".*.extract")
		if err != nil {
			return fmt.Errorf("%s: %w", a.tool, err)
		}
		defer os.Remove(out.Name())
		defer out.Close()
		if err := extract(dl, a.archive, filepath.Base(dst), out); err != nil {
			return fmt.Errorf("%s: unpack %s: %w", a.tool, a.name, err)
		}
		bin = out
	}
	if err := bin.Close(); err != nil {
		return fmt.Errorf("%s: %w", a.tool, err)
	}
	if err := os.Chmod(bin.Name(), 0o755); err != nil {
		return fmt.Errorf("%s: %w", a.tool, err)
	}
	// Windows can't replace a running .exe but can rename it, so move the old one aside first.
	old := dst + ".old"
	os.Remove(old)
	moved := os.Rename(dst, old) == nil
	if err := os.Rename(bin.Name(), dst); err != nil {
		if moved {
			os.Rename(old, dst)
		}
		return fmt.Errorf("%s: install: %w", a.tool, err)
	}
	if moved {
		os.Remove(old) // fails while the old binary still runs on Windows; Ensure sweeps it later
	}
	return nil
}

// extract copies the archive entry whose base name is binName into out.
func extract(f *os.File, kind, binName string, out io.Writer) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	switch kind {
	case ".zip":
		st, err := f.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(f, st.Size())
		if err != nil {
			return err
		}
		for _, e := range zr.File {
			if path.Base(e.Name) != binName || e.FileInfo().IsDir() {
				continue
			}
			r, err := e.Open()
			if err != nil {
				return err
			}
			defer r.Close()
			_, err = io.Copy(out, r)
			return err
		}
	case ".tar.xz":
		xr, err := xz.NewReader(f)
		if err != nil {
			return err
		}
		tr := tar.NewReader(xr)
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == binName {
				_, err = io.Copy(out, tr)
				return err
			}
		}
	}
	return fmt.Errorf("%s not found in archive", binName)
}

// UpdateLoop checks for a new yt-dlp now and every UpdateInterval until ctx is done,
// replacing the downloaded yt-dlp in place (SPEC §7.5 step 4). A PATH yt-dlp that Ensure
// fell back to is left alone. Failures are logged and retried after RetryInterval.
// It returns immediately; checks run on the Clock. Call it after Ensure.
func (i *Installer) UpdateLoop(ctx context.Context) {
	i.defaults()
	var tick func()
	tick = func() {
		if ctx.Err() != nil {
			return
		}
		next := UpdateInterval
		if err := i.updateYtDlp(ctx); err != nil {
			next = RetryInterval
			i.Log.Warn("yt-dlp update check failed; will retry", "err", err, "in", next)
		}
		// After cancel, at most one pending timer remains; it fires once and returns above.
		i.Clock.AfterFunc(next, tick)
	}
	i.Clock.AfterFunc(0, tick)
}

func (i *Installer) updateYtDlp(ctx context.Context) error {
	dst := i.binPath("yt-dlp")
	if _, err := os.Stat(dst); err != nil {
		return nil // Ensure fell back to PATH or never ran
	}
	a, err := assetFor("yt-dlp", i.GOOS, i.GOARCH)
	if err != nil {
		return err
	}
	want, err := i.publishedSum(ctx, a)
	if err != nil {
		return err
	}
	if have, err := fileSum(dst); err == nil && have == want {
		return nil
	}
	if err := i.install(ctx, a, want, dst); err != nil {
		return err
	}
	i.Log.Info("updated yt-dlp")
	return nil
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
