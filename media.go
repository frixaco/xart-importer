package main

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
)

type tweet struct {
	ID      string    `json:"id"`
	User    string    `json:"user"`
	Name    string    `json:"name"`
	Text    string    `json:"text"`
	Created time.Time `json:"created"`
	nMedia  int
}

func (t tweet) URL() string { return fmt.Sprintf("https://x.com/%s/status/%s", t.User, t.ID) }

type media struct {
	Key    string `json:"key"`  // unique in one run: bookmark ID + media key
	Type   string `json:"type"` // photo | video | animated_gif
	URL    string `json:"-"`    // best quality; empty for HLS-only video
	Ext    string `json:"-"`
	Thumb  string `json:"thumb"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	OK     bool   `json:"ok"`     // has a downloadable URL
	Quoted bool   `json:"quoted"` // from the quoted post
	Index  int    `json:"index"`  // position in its own post, from 0
	Tweet  tweet  `json:"tweet"`  // the post that owns this media
}

type bookmark struct {
	Tweet tweet   `json:"tweet"` // the bookmarked post
	Media []media `json:"media"` // its media, then the quoted post's media
}

// Wire types for the parts of X's GraphQL tweet that refs uses.
type rawTweet struct {
	Typename string    `json:"__typename"`
	Inner    *rawTweet `json:"tweet"` // TweetWithVisibilityResults
	RestID   string    `json:"rest_id"`
	Core     struct {
		UserResults struct {
			Result struct {
				Core   rawUser `json:"core"`
				Legacy rawUser `json:"legacy"`
			} `json:"result"`
		} `json:"user_results"`
	} `json:"core"`
	NoteTweet struct {
		Results struct {
			Result struct {
				Text string `json:"text"`
			} `json:"result"`
		} `json:"note_tweet_results"`
	} `json:"note_tweet"`
	Legacy struct {
		FullText         string `json:"full_text"`
		CreatedAt        string `json:"created_at"`
		ExtendedEntities struct {
			Media []rawMedia `json:"media"`
		} `json:"extended_entities"`
		Entities struct {
			Media []rawMedia `json:"media"`
		} `json:"entities"`
	} `json:"legacy"`
	Quoted struct {
		Result *rawTweet `json:"result"`
	} `json:"quoted_status_result"`
}

type rawUser struct {
	ScreenName string `json:"screen_name"`
	Name       string `json:"name"`
}

type rawMedia struct {
	IDStr    string `json:"id_str"`
	MediaKey string `json:"media_key"`
	Type     string `json:"type"`
	URL      string `json:"media_url_https"`
	Original struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"original_info"`
	Video struct {
		Variants []struct {
			Bitrate     int    `json:"bitrate"`
			ContentType string `json:"content_type"`
			URL         string `json:"url"`
		} `json:"variants"`
	} `json:"video_info"`
}

func (r *rawTweet) unwrap() *rawTweet {
	if r != nil && r.Typename == "TweetWithVisibilityResults" && r.Inner != nil {
		return r.Inner
	}
	return r
}

var trailingTco = regexp.MustCompile(`\s*https://t\.co/\w+\s*$`)

func (r *rawTweet) info() tweet {
	u := r.Core.UserResults.Result
	t := tweet{ID: r.RestID, User: u.Core.ScreenName, Name: u.Core.Name}
	if t.User == "" {
		t.User, t.Name = u.Legacy.ScreenName, u.Legacy.Name
	}
	if t.User == "" {
		t.User = "unknown"
	}
	text := r.NoteTweet.Results.Result.Text
	if text == "" {
		text = r.Legacy.FullText
	}
	t.Text = strings.TrimSpace(html.UnescapeString(trailingTco.ReplaceAllString(text, "")))
	t.Created, _ = time.Parse(time.RubyDate, r.Legacy.CreatedAt)
	return t
}

// bestMedia follows the userscript: photos at name=orig, videos as the
// highest-bitrate MP4.
func bestMedia(m rawMedia) (url, ext, thumb string) {
	if m.Type == "photo" {
		mm := regexp.MustCompile(`^(.*/media/[A-Za-z0-9_-]+)\.(\w+)`).FindStringSubmatch(m.URL)
		if mm == nil {
			return m.URL, "jpg", m.URL
		}
		ext = mm[2]
		if ext == "jpeg" {
			ext = "jpg"
		}
		return mm[1] + "?format=" + ext + "&name=orig", ext, mm[1] + "?format=jpg&name=small"
	}
	thumb = m.URL + "?name=small"
	vs := m.Video.Variants
	sort.SliceStable(vs, func(i, j int) bool { return vs[i].Bitrate > vs[j].Bitrate })
	for _, v := range vs {
		if v.ContentType == "video/mp4" && v.URL != "" {
			return strings.SplitN(v.URL, "?", 2)[0], "mp4", thumb
		}
	}
	return "", "mp4", thumb
}

func (r *rawTweet) media(bookmarkID string, quoted bool) []media {
	list := r.Legacy.ExtendedEntities.Media
	if len(list) == 0 {
		list = r.Legacy.Entities.Media
	}
	t := r.info()
	t.nMedia = len(list)
	var out []media
	for i, m := range list {
		key := m.MediaKey
		if key == "" {
			key = m.IDStr
		}
		url, ext, thumb := bestMedia(m)
		out = append(out, media{
			Key: bookmarkID + ":" + key, Type: m.Type, URL: url, Ext: ext, Thumb: thumb,
			Width: m.Original.Width, Height: m.Original.Height, OK: url != "", Quoted: quoted, Index: i, Tweet: t,
		})
	}
	return out
}

func parseBookmarks(body []byte) ([]bookmark, string, error) {
	var d struct {
		Data struct {
			Timeline struct {
				Timeline struct {
					Instructions []struct {
						Entries []struct {
							EntryID string `json:"entryId"`
							Content struct {
								Value       string `json:"value"`
								ItemContent struct {
									Results struct {
										Result *rawTweet `json:"result"`
									} `json:"tweet_results"`
								} `json:"itemContent"`
							} `json:"content"`
						} `json:"entries"`
					} `json:"instructions"`
				} `json:"timeline"`
			} `json:"bookmark_timeline_v2"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return nil, "", fmt.Errorf("bookmarks: %w", err)
	}
	var out []bookmark
	next := ""
	for _, ins := range d.Data.Timeline.Timeline.Instructions {
		for _, e := range ins.Entries {
			if strings.HasPrefix(e.EntryID, "cursor-bottom") {
				next = e.Content.Value
				continue
			}
			r := e.Content.ItemContent.Results.Result.unwrap()
			if r == nil || r.RestID == "" {
				continue
			}
			b := bookmark{Tweet: r.info(), Media: r.media(r.RestID, false)}
			if q := r.Quoted.Result.unwrap(); q != nil && q.RestID != "" {
				own := map[string]bool{}
				for _, m := range b.Media {
					own[m.Key] = true
				}
				for _, m := range q.media(r.RestID, true) {
					if !own[m.Key] {
						b.Media = append(b.Media, m)
					}
				}
			}
			out = append(out, b)
		}
	}
	return out, next, nil
}

// fileName matches the userscript: user-yyyymmdd-id-NNofMM-kind.ext
func (m media) fileName() string {
	safe := regexp.MustCompile(`[^A-Za-z0-9_]`).ReplaceAllString(m.Tweet.User, "_")
	kind := m.Type
	if kind == "animated_gif" {
		kind = "gif"
	}
	parts := []string{safe}
	if !m.Tweet.Created.IsZero() {
		parts = append(parts, m.Tweet.Created.UTC().Format("20060102"))
	}
	parts = append(parts, m.Tweet.ID, fmt.Sprintf("%02dof%02d", m.Index+1, m.Tweet.nMedia))
	return strings.Join(parts, "-") + "-" + kind + "." + m.Ext
}
