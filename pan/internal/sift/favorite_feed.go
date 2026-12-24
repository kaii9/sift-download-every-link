package sift

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
)

// Read only the saved lists the browser actually loads. Do not match similar
// profile, recommended, liked or search feeds.
func isSavedFeed(site, raw string) bool {
	if site != "douyin.com" && site != "xiaohongshu.com" && site != "tiktok.com" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || (u.Host != site && !strings.HasSuffix(u.Host, "."+site)) {
		return false
	}
	path := strings.TrimSuffix(u.Path, "/")
	switch site {
	case "douyin.com":
		return path == "/aweme/v1/web/aweme/listcollection" || path == "/aweme/v1/web/aweme/list/collection"
	case "xiaohongshu.com":
		return path == "/api/sns/web/v1/note/collect/page" || path == "/api/sns/web/v2/note/collect/page"
	case "tiktok.com":
		return path == "/api/user/collect/item_list" || path == "/api/user/collect/video_list"
	}
	return false
}

func savedResponse(call pageCall, id string) map[string]any {
	res, err := call("Network.getResponseBody", map[string]any{"requestId": id})
	if err != nil {
		return nil
	}
	body := asStr(res["body"])
	if res["base64Encoded"] == true {
		raw, err := base64.StdEncoding.DecodeString(body)
		if err != nil {
			return nil
		}
		body = string(raw)
	}
	var root map[string]any
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&root) != nil {
		return nil
	}
	return root
}

func savedFeedEntries(call pageCall, site string, ids []string) ([]CollectionEntry, bool) {
	var entries []CollectionEntry
	var more, missed bool
	for _, id := range ids {
		root := savedResponse(call, id)
		var list []any
		if site == "xiaohongshu.com" {
			root = asMap(root["data"])
		}
		switch site {
		case "xiaohongshu.com":
			list = asSlice(root["notes"])
		case "douyin.com":
			list = asSlice(root["aweme_list"])
		case "tiktok.com":
			list = asSlice(root["itemList"])
		}
		if list == nil {
			missed = true
			continue
		}
		more = root["has_more"] == true || asStr(root["has_more"]) == "1" || root["hasMore"] == true || asStr(root["hasMore"]) == "1"
		for _, raw := range list {
			item := asMap(raw)
			author := asMap(item["author"])
			e := CollectionEntry{Title: asStr(item["desc"]), Uploader: asStr(author["nickname"])}
			switch site {
			case "douyin.com":
				e = douyinEntry(item)
			case "xiaohongshu.com":
				e.Title = firstNonEmpty(asStr(item["display_title"]), asStr(item["title"]))
				e.Uploader = asStr(asMap(item["user"])["nickname"])
				e.URL = "https://www.xiaohongshu.com/explore/" + firstNonEmpty(asStr(item["note_id"]), asStr(item["id"]))
				if token := asStr(item["xsec_token"]); token != "" {
					e.URL += "?xsec_token=" + url.QueryEscape(token)
				}
			case "tiktok.com":
				kind := "video"
				if item["imagePost"] != nil {
					kind = "photo"
				}
				e.URL = "https://www.tiktok.com/@" + asStr(author["uniqueId"]) + "/" + kind + "/" + asStr(item["id"])
			}
			entries = append(entries, e)
		}
	}
	normalized := normalizeSavedItems(site, entries)
	return normalized, missed || more || len(normalized) < len(entries)
}
