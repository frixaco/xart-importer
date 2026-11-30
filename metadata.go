package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"time"
)

// Embedded metadata, ported from the userscript, so Photos shows the author,
// post link and text as the title and caption.

type mediaInfo struct{ url, author, date, title, description string }

func infoFor(t tweet) mediaInfo {
	author := "@" + t.User
	if t.Name != "" {
		author = t.Name + " (@" + t.User + ")"
	}
	i := mediaInfo{url: t.URL(), author: author, title: author + " on X"}
	if !t.Created.IsZero() {
		i.date = t.Created.UTC().Format(time.RFC3339)
	}
	i.description = author + "\n" + i.url
	if t.Text != "" {
		i.description = t.Text + "\n\n" + i.description
	}
	return i
}

func xmlEsc(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

func xmpPacket(i mediaInfo) string {
	alt := func(v string) string {
		return `<rdf:Alt><rdf:li xml:lang="x-default">` + xmlEsc(v) + `</rdf:li></rdf:Alt>`
	}
	s := "<?xpacket begin=\"\uFEFF\" id=\"W5M0MpCehiHzreSzNTczkc9d\"?>" +
		`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">` +
		`<rdf:Description rdf:about="" xmlns:dc="http://purl.org/dc/elements/1.1/"` +
		` xmlns:photoshop="http://ns.adobe.com/photoshop/1.0/" xmlns:xmp="http://ns.adobe.com/xap/1.0/">` +
		`<dc:title>` + alt(i.title) + `</dc:title>` +
		`<dc:description>` + alt(i.description) + `</dc:description>` +
		`<dc:creator><rdf:Seq><rdf:li>` + xmlEsc(i.author) + `</rdf:li></rdf:Seq></dc:creator>` +
		`<dc:source>` + xmlEsc(i.url) + `</dc:source>` +
		`<photoshop:Credit>` + xmlEsc(i.author) + `</photoshop:Credit>` +
		`<photoshop:Source>` + xmlEsc(i.url) + `</photoshop:Source>`
	if i.date != "" {
		s += `<photoshop:DateCreated>` + i.date + `</photoshop:DateCreated>`
	}
	return s + `</rdf:Description></rdf:RDF></x:xmpmeta><?xpacket end="w"?>`
}

func be32(n int) []byte { return binary.BigEndian.AppendUint32(nil, uint32(n)) }

func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func tagJPEG(b []byte, i mediaInfo) []byte {
	if len(b) < 6 || b[0] != 0xff || b[1] != 0xd8 {
		return nil
	}
	payload := append([]byte("http://ns.adobe.com/xap/1.0/\x00"), xmpPacket(i)...)
	if len(payload)+2 > 0xffff {
		return nil
	}
	at := 2
	if b[2] == 0xff && b[3] == 0xe0 { // after a leading JFIF APP0
		at = 4 + (int(b[4])<<8 | int(b[5]))
	}
	n := len(payload) + 2
	return join(b[:at], []byte{0xff, 0xe1, byte(n >> 8), byte(n)}, payload, b[at:])
}

func tagPNG(b []byte, i mediaInfo) []byte {
	if len(b) < 33 || !bytes.Equal(b[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		return nil
	}
	body := join([]byte("iTXt"), []byte("XML:com.adobe.xmp\x00\x00\x00\x00\x00"), []byte(xmpPacket(i)))
	chunk := join(be32(len(body)-4), body, be32(int(crc32.ChecksumIEEE(body))))
	at := 8 + 12 + int(binary.BigEndian.Uint32(b[8:12])) // after IHDR
	return join(b[:at], chunk, b[at:])
}

func box(typ string, parts ...[]byte) []byte {
	body := join(parts...)
	return join(be32(len(body)+8), []byte(typ), body)
}

func quickTimeMeta(i mediaInfo) []byte {
	type kv struct{ k, v string }
	var items []kv
	for _, x := range []kv{
		{"com.apple.quicktime.title", i.title},
		{"com.apple.quicktime.description", i.description},
		{"com.apple.quicktime.author", i.author},
		{"com.apple.quicktime.artist", i.author},
		{"com.apple.quicktime.comment", i.url},
		{"com.apple.quicktime.creationdate", i.date},
	} {
		if x.v != "" {
			items = append(items, x)
		}
	}
	hdlr := box("hdlr", make([]byte, 8), []byte("mdta"), make([]byte, 13))
	keys := [][]byte{make([]byte, 4), be32(len(items))}
	ilst := [][]byte{}
	for n, x := range items {
		keys = append(keys, box("mdta", []byte(x.k)))
		data := box("data", be32(1), make([]byte, 4), []byte(x.v)) // type 1 = UTF-8
		ilst = append(ilst, join(be32(len(data)+8), be32(n+1), data))
	}
	return box("meta", hdlr, box("keys", keys...), box("ilst", ilst...))
}

type mp4Box struct {
	typ         string
	start, size int
}

func mp4Children(b []byte, start, end int) []mp4Box {
	var out []mp4Box
	for o := start; o+8 <= end; {
		size := int(binary.BigEndian.Uint32(b[o:]))
		if size < 8 || o+size > end { // 64-bit or broken sizes: leave the file alone
			return nil
		}
		out = append(out, mp4Box{string(b[o+4 : o+8]), o, size})
		o += size
	}
	return out
}

func tagMP4(b []byte, i mediaInfo) []byte {
	var moov *mp4Box
	for _, x := range mp4Children(b, 0, len(b)) {
		if x.typ == "moov" {
			moov = &x
			break
		}
	}
	if moov == nil {
		return nil
	}
	inMoov := mp4Children(b, moov.start+8, moov.start+moov.size)
	if inMoov == nil {
		return nil
	}
	for _, x := range inMoov {
		if x.typ == "meta" {
			return nil
		}
	}
	meta := quickTimeMeta(i)
	end := moov.start + moov.size
	out := join(b[:end], meta, b[end:])
	binary.BigEndian.PutUint32(out[moov.start:], uint32(moov.size+len(meta)))
	// Media data after moov moves by len(meta): shift chunk offsets that point past moov.
	var walk func(list []mp4Box, path []string)
	walk = func(list []mp4Box, path []string) {
		for _, x := range list {
			if len(path) > 0 {
				if x.typ == path[0] {
					walk(mp4Children(b, x.start+8, x.start+x.size), path[1:])
				}
				continue
			}
			if x.typ != "stco" && x.typ != "co64" {
				continue
			}
			n := int(binary.BigEndian.Uint32(b[x.start+12:]))
			for k := 0; k < n; k++ {
				if x.typ == "stco" {
					p := x.start + 16 + k*4
					if v := binary.BigEndian.Uint32(b[p:]); int(v) >= end {
						binary.BigEndian.PutUint32(out[p:], v+uint32(len(meta)))
					}
				} else {
					p := x.start + 16 + k*8
					if v := binary.BigEndian.Uint64(b[p:]); v >= uint64(end) {
						binary.BigEndian.PutUint64(out[p:], v+uint64(len(meta)))
					}
				}
			}
		}
	}
	walk(inMoov, []string{"trak", "mdia", "minf", "stbl"})
	return out
}

// tagMedia returns b with embedded metadata, or b unchanged if the format is
// not supported.
func tagMedia(b []byte, ext string, t tweet) (out []byte) {
	defer func() {
		if recover() != nil || out == nil {
			out = b
		}
	}()
	i := infoFor(t)
	switch ext {
	case "jpg":
		return tagJPEG(b, i)
	case "png":
		return tagPNG(b, i)
	case "mp4":
		return tagMP4(b, i)
	}
	return nil
}
