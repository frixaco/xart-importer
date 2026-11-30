package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync"
	"time"
)

// xTab is a hidden, unfocused Helium tab on x.com. It is not in the tab strip,
// and it uses the signed-in Helium profile. All X calls run inside it as the
// page's own requests.
type xTab struct {
	c       *cdp
	target  string
	session string
	// The Bookmarks request the page made itself. Later pages reuse its URL
	// (with another cursor) and headers.
	bookmarksURL string
	headers      map[string]string
}

// openX opens the tab and loads the bookmarks page. If user is set, it first
// switches Helium to that X account, when it is signed in but not active.
func openX(ctx context.Context, c *cdp, user string) (*xTab, error) {
	t := &xTab{c: c}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := c.call(ctx, "", "Target.createTarget", map[string]any{
		"url": "about:blank", "background": true, "hidden": true, "focus": false,
	}, &created); err != nil {
		return nil, err
	}
	t.target = created.TargetID
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.target, "flatten": true}, &att); err != nil {
		t.close()
		return nil, err
	}
	t.session = att.SessionID
	if err := t.cmd(ctx, "Network.enable", nil); err != nil {
		t.close()
		return nil, err
	}
	if err := t.loadBookmarks(ctx); err != nil {
		t.close()
		return nil, err
	}
	if user != "" {
		if err := t.useAccount(ctx, user); err != nil {
			t.close()
			return nil, err
		}
	}
	return t, nil
}

// loadBookmarks opens the bookmarks page and records the Bookmarks request
// that the page makes.
func (t *xTab) loadBookmarks(ctx context.Context) error {
	c := t.c
	var once sync.Once
	got := make(chan struct{})
	bookmarksRe := regexp.MustCompile(`/graphql/[^/]+/Bookmarks\?`)
	c.onEvent = func(m cdpMsg) {
		if m.SessionID != t.session || m.Method != "Network.requestWillBeSent" {
			return
		}
		var p struct {
			Request struct {
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
			} `json:"request"`
		}
		if json.Unmarshal(m.Params, &p) == nil && bookmarksRe.MatchString(p.Request.URL) {
			once.Do(func() {
				t.bookmarksURL, t.headers = p.Request.URL, p.Request.Headers
				close(got)
			})
		}
	}
	defer func() { c.onEvent = nil }()
	if err := t.cmd(ctx, "Page.navigate", map[string]any{"url": "https://x.com/i/bookmarks"}); err != nil {
		return err
	}
	select {
	case <-got:
		return nil
	case <-time.After(40 * time.Second):
	case <-ctx.Done():
		return ctx.Err()
	}
	var href string
	_ = t.eval(ctx, "location.href", &href)
	if strings.Contains(href, "login") || strings.Contains(href, "/flow") {
		return errors.New("X is signed out in Helium. Sign in at x.com, then run this again")
	}
	return fmt.Errorf("the bookmarks page did not load (at %s)", href)
}

// activeUserID reads the ID of the active X account from the twid cookie.
func (t *xTab) activeUserID(ctx context.Context) (string, error) {
	var id string
	err := t.eval(ctx, `decodeURIComponent((document.cookie.match(/(?:^|; )twid=([^;]*)/) || [, ""])[1]).replace(/^u=/, "")`, &id)
	if err == nil && id == "" {
		err = errors.New("the active X account is not known (no twid cookie)")
	}
	return id, err
}

// useAccount makes the signed-in X account with this username the active
// one. It switches like X's account menu does, then loads the bookmarks page
// again, because a switch clears the page's cookies until the next load.
func (t *xTab) useAccount(ctx context.Context, user string) error {
	user = strings.TrimPrefix(user, "@")
	var res struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	if err := t.eval(ctx, `(async () => {
		const r = await fetch("/i/api/1.1/account/multi/list.json", { credentials: "include", headers: `+js(t.apiHeaders())+` });
		return { status: r.status, body: await r.text() };
	})()`, &res); err != nil {
		return err
	}
	var list struct {
		Users []struct {
			ID   string `json:"user_id"`
			Name string `json:"screen_name"`
		} `json:"users"`
	}
	if res.Status != 200 || json.Unmarshal([]byte(res.Body), &list) != nil {
		return fmt.Errorf("account list: HTTP %d: %.200s", res.Status, res.Body)
	}
	want := ""
	var names []string
	for _, u := range list.Users {
		names = append(names, "@"+u.Name)
		if strings.EqualFold(u.Name, user) {
			want = u.ID
		}
	}
	if want == "" {
		return fmt.Errorf("@%s is not signed in to X in Helium (signed in: %s). Add the account at x.com, then run this again", user, strings.Join(names, ", "))
	}
	active, err := t.activeUserID(ctx)
	if err != nil {
		return err
	}
	if active == want {
		return nil
	}

	fmt.Printf("Switching X to @%s…\n", user)
	h := t.apiHeaders()
	h["content-type"] = "application/x-www-form-urlencoded"
	if err := t.eval(ctx, `(async () => {
		const r = await fetch("/i/api/1.1/account/multi/switch.json", {
			method: "POST", credentials: "include", headers: `+js(h)+`, body: "user_id=" + `+js(want)+`,
		});
		return { status: r.status, body: await r.text() };
	})()`, &res); err != nil {
		return err
	}
	if res.Status != 200 {
		return fmt.Errorf("account switch: HTTP %d: %.200s", res.Status, res.Body)
	}
	if err := t.loadBookmarks(ctx); err != nil {
		return err
	}
	if active, err = t.activeUserID(ctx); err != nil {
		return err
	}
	if active != want {
		return fmt.Errorf("the switch to @%s did not take effect", user)
	}
	return nil
}

func (t *xTab) cmd(ctx context.Context, method string, params any) error {
	return t.c.call(ctx, t.session, method, params, nil)
}

// eval runs an async JS expression in the page and decodes its JSON value.
func (t *xTab) eval(ctx context.Context, expr string, out any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := t.c.call(ctx, t.session, "Runtime.evaluate", map[string]any{
		"expression": expr, "awaitPromise": true, "returnByValue": true,
	}, &r); err != nil {
		return err
	}
	if r.Exception != nil {
		return fmt.Errorf("page: %s %s", r.Exception.Text, r.Exception.Exception.Description)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, out)
}

func (t *xTab) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = t.c.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.target}, nil)
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// apiHeaders are the page's own headers without the per-request transaction ID.
func (t *xTab) apiHeaders() map[string]string {
	h := map[string]string{}
	for k, v := range t.headers {
		switch strings.ToLower(k) {
		case "x-client-transaction-id", "referer", "user-agent", "accept-language":
			continue
		}
		if strings.HasPrefix(strings.ToLower(k), "sec-") {
			continue
		}
		h[k] = v
	}
	return h
}

// bookmarksPage returns one page of bookmarks and the cursor of the next page.
func (t *xTab) bookmarksPage(ctx context.Context, cursor string) ([]bookmark, string, error) {
	var res struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	err := t.eval(ctx, `(async () => {
		const u = new URL(`+js(t.bookmarksURL)+`);
		const v = JSON.parse(u.searchParams.get("variables"));
		const cursor = `+js(cursor)+`;
		if (cursor) v.cursor = cursor; else delete v.cursor;
		u.searchParams.set("variables", JSON.stringify(v));
		const r = await fetch(u, { credentials: "include", headers: `+js(t.apiHeaders())+` });
		return { status: r.status, body: await r.text() };
	})()`, &res)
	if err != nil {
		return nil, "", err
	}
	if res.Status != 200 {
		return nil, "", fmt.Errorf("bookmarks: HTTP %d: %.200s", res.Status, res.Body)
	}
	return parseBookmarks([]byte(res.Body))
}

// scanBookmarks reads bookmarks from the newest, until it reaches a known
// bookmark (one that an earlier run showed) or the end. It returns the new
// bookmarks with media, and the IDs of all new bookmarks.
func (t *xTab) scanBookmarks(ctx context.Context, known map[string]bool) ([]bookmark, []string, error) {
	var out []bookmark
	var ids []string
	seen := map[string]bool{}
	cursor := ""
	for page := 0; ; page++ {
		if page > 0 {
			sleep(ctx, 900, 1800)
		}
		bs, next, err := t.bookmarksPage(ctx, cursor)
		if err != nil {
			return out, ids, err
		}
		if len(bs) == 0 {
			break
		}
		reachedKnown := false
		for _, b := range bs {
			if known[b.Tweet.ID] {
				reachedKnown = true
				break
			}
			if seen[b.Tweet.ID] {
				continue
			}
			seen[b.Tweet.ID] = true
			ids = append(ids, b.Tweet.ID)
			if len(b.Media) > 0 {
				out = append(out, b)
			}
		}
		fmt.Printf("\rRead %d new bookmarks, %d with media…", len(ids), len(out))
		if reachedKnown || next == "" || next == cursor {
			break
		}
		cursor = next
	}
	fmt.Println()
	return out, ids, nil
}

var (
	deleteQIDRe = regexp.MustCompile(`queryId:"([^"]+)",operationName:"DeleteBookmark"`)
	deleteQID   string
)

func (t *xTab) unbookmark(ctx context.Context, id string) error {
	if deleteQID == "" {
		var main string
		if err := t.eval(ctx, `(async () => {
			const s = [...document.scripts].map(s => s.src).find(s => /\/client-web\/main\.[^/]+\.js/.test(s));
			return s ? await (await fetch(s)).text() : "";
		})()`, &main); err != nil {
			return err
		}
		m := deleteQIDRe.FindStringSubmatch(main)
		if m == nil {
			return errors.New("DeleteBookmark query ID not found in X's main.js")
		}
		deleteQID = m[1]
	}
	var res struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	h := t.apiHeaders()
	h["content-type"] = "application/json"
	if err := t.eval(ctx, `(async () => {
		const r = await fetch("/i/api/graphql/`+deleteQID+`/DeleteBookmark", {
			method: "POST", credentials: "include", headers: `+js(h)+`,
			body: JSON.stringify({ variables: { tweet_id: `+js(id)+` }, queryId: `+js(deleteQID)+` }),
		});
		return { status: r.status, body: await r.text() };
	})()`, &res); err != nil {
		return err
	}
	if res.Status != 200 || !strings.Contains(res.Body, `"Done"`) {
		return fmt.Errorf("DeleteBookmark %s: HTTP %d: %.200s", id, res.Status, res.Body)
	}
	return nil
}

func sleep(ctx context.Context, minMs, maxMs int) {
	d := time.Duration(minMs+rand.IntN(maxMs-minMs+1)) * time.Millisecond
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
