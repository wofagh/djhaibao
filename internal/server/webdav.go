package server

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

type multistatus struct {
	Responses []struct {
		Href      string `xml:"href"`
		Propstats []struct {
			Status string `xml:"status"`
			Prop   struct {
				ResourceType struct {
					Collection *struct{} `xml:"collection"`
				} `xml:"resourcetype"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func (a *App) scanDAV(l Library) ([]storedItem, error) {
	base, _ := url.Parse(l.Root)
	basePath := strings.TrimRight(base.Path, "/") + "/"
	queue := []string{""}
	visited := map[string]bool{}
	out := []storedItem{}
	for len(queue) > 0 {
		if len(visited) > 10000 || len(out) > 50000 {
			return nil, errors.New("WebDAV scan limit exceeded")
		}
		dir := queue[0]
		queue = queue[1:]
		if visited[dir] {
			continue
		}
		visited[dir] = true
		target := *base
		target.Path = basePath + dir
		target.RawPath = ""
		req, e := http.NewRequest("PROPFIND", target.String(), strings.NewReader(`<?xml version="1.0"?><propfind xmlns="DAV:"><prop><resourcetype/></prop></propfind>`))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Depth", "1")
		req.Header.Set("Content-Type", "application/xml")
		davAuth(req, l)
		resp, e := a.client.Do(req)
		if e != nil {
			return nil, errors.New("WebDAV request failed")
		}
		if resp.StatusCode != 207 {
			resp.Body.Close()
			return nil, fmt.Errorf("WebDAV returned %d", resp.StatusCode)
		}
		b, e := io.ReadAll(io.LimitReader(resp.Body, 4<<20+1))
		resp.Body.Close()
		if e != nil || len(b) > 4<<20 {
			return nil, errors.New("WebDAV response too large or unreadable")
		}
		var ms multistatus
		if e = xml.Unmarshal(b, &ms); e != nil {
			return nil, errors.New("invalid WebDAV response")
		}
		for _, entry := range ms.Responses {
			href, e := url.Parse(entry.Href)
			if e != nil {
				continue
			}
			resolved := target.ResolveReference(href)
			if !strings.EqualFold(resolved.Scheme, base.Scheme) || !strings.EqualFold(resolved.Host, base.Host) || resolved.RawQuery != "" || resolved.Fragment != "" {
				continue
			}
			p := resolved.Path
			if !strings.HasPrefix(p, basePath) {
				continue
			}
			rel := strings.TrimPrefix(p, basePath)
			if rel == "" || path.Clean(rel) != strings.TrimSuffix(rel, "/") || strings.HasPrefix(rel, "../") {
				continue
			}
			parent := path.Dir(strings.TrimSuffix(rel, "/"))
			if parent == "." {
				parent = ""
			} else {
				parent += "/"
			}
			if parent != dir {
				continue
			}
			isDir := false
			valid := false
			for _, ps := range entry.Propstats {
				if strings.Contains(ps.Status, " 200 ") {
					valid = true
					if ps.Prop.ResourceType.Collection != nil {
						isDir = true
					}
					break
				}
			}
			if !valid {
				continue
			}
			if isDir {
				if strings.Count(rel, "/") < 32 {
					queue = append(queue, strings.TrimSuffix(rel, "/")+"/")
				}
				continue
			}
			if isVideo(rel) {
				out = append(out, storedItem{ID: itemID(l.ID, rel), LibraryID: l.ID, Name: strings.TrimSuffix(path.Base(rel), path.Ext(rel)), RelativePath: rel, Kind: "webdav"})
			}
		}
	}
	return out, nil
}
