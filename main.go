// refs shows new X bookmarks with media on a page in the local network. The
// picked media go to Photos as Hidden items at original quality, and their
// posts are removed from bookmarks.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed picker.html
var pickerHTML []byte

type historyEntry struct {
	Time     time.Time `json:"time"`
	Bookmark string    `json:"bookmark"` // URL of the bookmarked post
	Post     string    `json:"post"`     // URL of the post that owns the media (differs for quoted media)
	File     string    `json:"file"`
	PhotosID string    `json:"photosId"`
}

func main() {
	user := flag.String("user", "", "X username to use; refs switches Helium to this signed-in account if another one is active")
	port := flag.Int("port", 8765, "port of the picker page")
	cdpPort := flag.Int("cdp-port", 9222, "Helium remote debugging port")
	trace := flag.String("trace", "", "write a record of each saved item, and the IDs of the shown bookmarks, to this folder; later runs with the same folder show only new bookmarks (off by default)")
	saveTo := flag.String("save-to", "", "save files to this folder instead of Photos (required outside macOS)")
	keepBookmarks := flag.Bool("keep-bookmarks", false, "do not remove bookmarks after saving")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, opts{*user, *port, *cdpPort, *trace, *saveTo, *keepBookmarks}); err != nil {
		fmt.Fprintln(os.Stderr, "refs:", err)
		os.Exit(1)
	}
}

type opts struct {
	user          string
	port, cdpPort int
	trace, saveTo string
	keepBookmarks bool
}

func run(ctx context.Context, o opts) error {
	if o.saveTo == "" && !hasPhotos {
		return errors.New("Photos needs macOS. Use --save-to <folder>")
	}

	c, err := connectBrowser(ctx, fmt.Sprintf("http://127.0.0.1:%d", o.cdpPort), o.cdpPort)
	if err != nil {
		return err
	}
	defer c.close()
	tab, err := openX(ctx, c, o.user)
	if err != nil {
		return err
	}
	defer tab.close()

	known, err := readSeen(o.trace)
	if err != nil {
		return err
	}
	bms, newIDs, err := tab.scanBookmarks(ctx, known)
	if err != nil {
		return err
	}
	byKey := map[string]media{}
	for _, b := range bms {
		for _, m := range b.Media {
			byKey[m.Key] = m
		}
	}

	var (
		mu      sync.Mutex
		started bool
		done    bool
		logs    []string
	)
	logf := func(f string, a ...any) {
		s := fmt.Sprintf(f, a...)
		fmt.Println(s)
		mu.Lock()
		logs = append(logs, s)
		mu.Unlock()
	}
	finished := make(chan struct{})

	mux := http.NewServeMux()
	base := "/"
	mux.HandleFunc("GET "+base+"{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/html; charset=utf-8")
		w.Write(pickerHTML)
	})
	mux.HandleFunc("GET "+base+"data", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		s := started
		mu.Unlock()
		writeJSON(w, map[string]any{"done": s, "bookmarks": bms})
	})
	mux.HandleFunc("GET "+base+"status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		writeJSON(w, map[string]any{"done": done, "log": append([]string{}, logs...)})
	})
	mux.HandleFunc("POST "+base+"confirm", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Keys []string `json:"keys"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var picks []media
		for _, k := range req.Keys {
			m, ok := byKey[k]
			if !ok || !m.OK {
				http.Error(w, "unknown item "+k, 400)
				return
			}
			picks = append(picks, m)
		}
		mu.Lock()
		if started || len(picks) == 0 {
			mu.Unlock()
			http.Error(w, "already saving, or nothing picked", 409)
			return
		}
		started = true
		mu.Unlock()
		w.WriteHeader(202)
		go func() {
			err := save(ctx, tab, picks, newIDs, o, logf)
			if err != nil {
				logf("Error: %v", err)
			}
			mu.Lock()
			done = true
			mu.Unlock()
			close(finished)
		}()
	})

	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", o.port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()

	fmt.Printf("%d new bookmarks with media. Open the picker:\n", len(bms))
	for _, ip := range localIPs() {
		fmt.Printf("  http://%s:%d\n", ip, o.port)
	}
	fmt.Println("Press Ctrl-C to quit without saving.")

	select {
	case <-ctx.Done():
		fmt.Println("\nStopped. Nothing was saved.")
		return nil
	case <-finished:
		time.Sleep(3 * time.Second) // let the page read the final status
		return nil
	}
}

// save downloads the picks, adds them to Photos as Hidden in one batch,
// records them and the shown bookmarks in the trace, then removes their
// bookmarks.
func save(ctx context.Context, tab *xTab, picks []media, shown []string, o opts, logf func(string, ...any)) error {
	root, err := repoDir()
	if err != nil {
		return err
	}
	work := filepath.Join(root, ".tmp")
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(work, "run-")
	if err != nil {
		return err
	}
	defer os.Remove(work) // only if no other run uses it
	defer os.RemoveAll(tmp)

	logf("Downloading %d items…", len(picks))
	paths := make([]string, len(picks))
	errs := make([]error, len(picks))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, m := range picks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			paths[i], errs[i] = download(ctx, m, tmp)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("download failed, nothing was saved: %w", err)
	}

	items := make([]importItem, len(picks))
	for i, m := range picks {
		items[i] = importItem{Path: paths[i], Video: m.Type != "photo"}
	}
	ids := make([]string, len(items))
	if o.saveTo != "" {
		if err := os.MkdirAll(o.saveTo, 0o755); err != nil {
			return err
		}
		for _, it := range items {
			if err := copyFile(it.Path, filepath.Join(o.saveTo, filepath.Base(it.Path))); err != nil {
				return fmt.Errorf("%w (bookmarks were not removed)", err)
			}
		}
	} else {
		logf("Adding %d items to Photos as Hidden…", len(items))
		var err error
		if ids, err = importHidden(items, tmp); err != nil {
			return fmt.Errorf("%w (bookmarks were not removed)", err)
		}
	}

	// Nothing about the bookmarks is kept on disk, unless --trace asks for a
	// record (post links, file names, Photos IDs and the shown bookmark IDs).
	posts := map[string]bool{}
	var trace []byte
	now := time.Now()
	for i, m := range picks {
		bid := strings.SplitN(m.Key, ":", 2)[0]
		posts[bid] = true
		b, _ := json.Marshal(historyEntry{Time: now, Bookmark: "https://x.com/i/status/" + bid, Post: m.Tweet.URL(), File: filepath.Base(paths[i]), PhotosID: ids[i]})
		trace = append(append(trace, b...), '\n')
	}
	if o.trace != "" {
		if err := appendFile(filepath.Join(o.trace, "history.jsonl"), trace); err != nil {
			return err
		}
		if err := appendFile(filepath.Join(o.trace, seenFile), []byte(strings.Join(shown, "\n")+"\n")); err != nil {
			return err
		}
	}
	if o.saveTo != "" {
		logf("Saved %d items to %s.", len(picks), o.saveTo)
	} else {
		logf("Saved %d items to Photos (Hidden).", len(picks))
	}

	if o.keepBookmarks {
		logf("Kept the bookmarks (--keep-bookmarks).")
		return nil
	}
	ids2 := make([]string, 0, len(posts))
	for id := range posts {
		ids2 = append(ids2, id)
	}
	sort.Strings(ids2)
	failed := unbookmarkAll(ctx, tab, ids2, func(id string) { logf("Removed bookmark %s", id) })
	for _, id := range failed {
		logf("Could not remove the bookmark of https://x.com/i/status/%s. Its media are saved, so remove it by hand.", id)
	}
	logf("Done.")
	return nil
}

// unbookmarkAll removes the bookmarks and returns the IDs that failed.
func unbookmarkAll(ctx context.Context, tab *xTab, ids []string, ok func(string)) []string {
	var failed []string
	for i, id := range ids {
		if i > 0 {
			sleep(ctx, 700, 1800)
		}
		if err := tab.unbookmark(ctx, id); err != nil {
			fmt.Fprintln(os.Stderr, err)
			failed = append(failed, id)
			continue
		}
		ok(id)
	}
	return failed
}

var httpClient = &http.Client{Timeout: 5 * time.Minute}

func download(ctx context.Context, m media, dir string) (string, error) {
	var last error
	for try := 0; try < 3; try++ {
		if try > 0 {
			sleep(ctx, 1000*try, 2000*try)
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", m.URL, nil)
		res, err := httpClient.Do(req)
		if err != nil {
			last = err
			continue
		}
		b, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || len(b) == 0 {
			last = fmt.Errorf("%s: HTTP %d %v", m.URL, res.StatusCode, err)
			continue
		}
		p := filepath.Join(dir, m.fileName())
		return p, os.WriteFile(p, tagMedia(b, m.Ext, m.Tweet), 0o644)
	}
	return "", last
}

// repoDir is the repository that holds the running binary: the parent of
// dist/ for a release build, else the binary's own folder. refs keeps its
// working files there and nowhere else.
func repoDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "dist" {
		dir = filepath.Dir(dir)
	}
	return dir, nil
}

func appendFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(b)
	return err
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("content-type", "application/json")
	w.Header().Set("cache-control", "no-store")
	json.NewEncoder(w).Encode(v)
}

// seenFile in the --trace folder lists the IDs of the bookmarks that earlier
// runs showed, one per line. The scan stops at the first of them.
const seenFile = "seen.txt"

func readSeen(trace string) (map[string]bool, error) {
	known := map[string]bool{}
	if trace == "" {
		return known, nil
	}
	b, err := os.ReadFile(filepath.Join(trace, seenFile))
	if errors.Is(err, os.ErrNotExist) {
		return known, nil
	}
	for _, id := range strings.Fields(string(b)) {
		known[id] = true
	}
	return known, err
}

// localIPs lists LAN and Tailscale (100.64.0.0/10) IPv4 addresses.
func localIPs() []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	if len(out) == 0 {
		out = []string{"127.0.0.1"}
	}
	return out
}
