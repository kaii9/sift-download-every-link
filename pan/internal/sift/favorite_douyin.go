package sift

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Douyin preloads several folders at once. Count only pages tagged with
// the selected folder's ID, including the first page loaded before the click.
type douyinRequests struct {
	key    string
	lists  []string
	videos []string
}

func (d *douyinRequests) observe(id, raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "www.douyin.com" {
		return
	}
	if d.key == "all" {
		if isSavedFeed("douyin.com", raw) {
			d.videos = append(d.videos, id)
		}
		return
	}
	switch strings.TrimSuffix(u.Path, "/") {
	case "/aweme/v1/web/collects/list":
		d.lists = append(d.lists, id)
	case "/aweme/v1/web/collects/video/list":
		if d.key != "" && "collects:"+u.Query().Get("collects_id") == d.key {
			d.videos = append(d.videos, id)
		}
	}
}

func appendDouyinSources(page *FavoritePage, data map[string]any) {
	for _, raw := range asSlice(data["collects_list"]) {
		f := asMap(raw)
		key := "collects:" + firstNonEmpty(asStr(f["collects_id_str"]), asStr(f["collects_id"]))
		if !douyinFolderID.MatchString(key) || asStr(f["collects_name"]) == "" {
			continue
		}
		name := asStr(f["collects_name"])
		count, _ := strconv.Atoi(asStr(f["total_number"]))
		duplicate := false
		for _, s := range page.Sources {
			if s.Key == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			page.Sources = append(page.Sources, CollectionSource{Key: key, Label: name, Count: count})
		}
	}
}

const dySelectFolders = `(()=>{
 if(location.host!=="www.douyin.com" || location.pathname!=="/user/self")return "";
 const tab=[...document.querySelectorAll('[role="tab"]')].find(n=>n.offsetHeight && n.innerText.trim()==="收藏夹");
 if(!tab)return /扫码登录|请先登录/.test(document.body.innerText)?"login":"";
 if(tab.getAttribute('aria-selected')!=='true')tab.click();
 return "folders";
})()`

const dyScroll = `(()=>{
 if(location.host!=="www.douyin.com" || location.pathname!=="/user/self")return false;
 const tab=[...document.querySelectorAll('[role="tab"]')].find(n=>n.offsetHeight && n.innerText.trim()==="收藏");
 if(!tab || tab.getAttribute('aria-selected')!=='true')return false;
 const lists=[...document.querySelectorAll('ul[data-e2e="scroll-list"],ul[data-e2e="user-post-list"],[data-e2e="user-collection-list"]')];
 const last=lists.filter(n=>n.offsetHeight).at(-1)?.lastElementChild ||
     [...document.querySelectorAll('a[href*="/video/"],a[href*="/note/"]')].filter(n=>n.offsetHeight && !n.closest('footer')).at(-1);
 last?.scrollIntoView({block:'end',behavior:'instant'});
 return !!last;
})()`

// Trigger the site's own pagination. Avoid clicking a namesake video or a
// different folder if the site presents duplicate labels.
const dyOpenFolder = `(label=>{
 const cards=[...document.querySelectorAll('ul[data-e2e="scroll-list"] > li')].filter(li=>li.offsetHeight);
 const matches=cards.map(li=>[...li.querySelectorAll("p")].find(p=>p.innerText.trim()===label)).filter(Boolean);
 if(matches.length!==1)return false;
 matches[0].click();
 return true;
})`

func (b *BrowserService) douyinFolders(ctx context.Context, target, key string, cookies []NetscapeCookie) (*FavoritePage, error) {
	page := &FavoritePage{Sources: []CollectionSource{{Key: "all", Label: "全部收藏"}}, Entries: []CollectionEntry{}}
	requests := douyinRequests{key: key}
	err := b.withSitePage(ctx, "douyin.com", target, cookies, requests.observe, func(call pageCall) error {
		eval := func(expr string) (any, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(450 * time.Millisecond):
			}
			res, err := call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true})
			if err != nil && ctx.Err() == nil && strings.Contains(strings.ToLower(err.Error()), "context") {
				return nil, nil
			}
			return asMap(res["result"])["value"], err
		}
		if key == "all" {
			page.Title, page.ActiveSource = "全部收藏", "all"
			return readDouyinVideos(page, &requests, call, eval)
		}
		next, idle := 0, 0
		more := true
		var state string
		for idle < 24 && more {
			script := dySelectFolders
			if next > 0 {
				script = dyScroll
			}
			v, err := eval(script)
			if err != nil {
				return err
			}
			if val, ok := v.(string); ok {
				state = val
			}
			idle++
			for next < len(requests.lists) {
				data := savedResponse(call, requests.lists[next])
				if data == nil {
					break
				}
				if asStr(data["status_code"]) != "0" {
					return errors.New("抖音未返回收藏夹，请在账号中心检查登录状态")
				}
				appendDouyinSources(page, data)
				more = data["has_more"] == true || asStr(data["has_more"]) == "1"
				next++
				idle = 0
			}
		}
		if state == "login" && next == 0 {
			return errors.New("抖音登录已过期，请在账号中心重新登录")
		}
		if next == 0 && state != "folders" {
			return errors.New("抖音未加载收藏夹标签，请检查登录状态和网站验证提示")
		}
		page.Partial = more
		if key == "" {
			return nil
		}
		var selected *CollectionSource
		for i := range page.Sources {
			if page.Sources[i].Key == key {
				selected = &page.Sources[i]
				break
			}
		}
		if selected == nil {
			return errors.New("未找到该抖音收藏夹，请刷新收藏夹列表")
		}
		page.ActiveSource = key
		page.Title = selected.Label
		if selected.Count == 0 && len(requests.videos) == 0 {
			return nil
		}
		label, _ := json.Marshal(selected.Label)
		var opened bool
		for i := 0; i < 8; i++ {
			v, err := eval(dyOpenFolder + "(" + string(label) + ")")
			if err != nil {
				return err
			}
			if v == true {
				opened = true
				break
			}
		}
		if !opened {
			return errors.New("无法唯一定位该抖音收藏夹，请刷新或检查是否重名")
		}
		return readDouyinVideos(page, &requests, call, eval)
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

func douyinEntry(item map[string]any) CollectionEntry {
	kind := "video"
	if len(asSlice(item["images"])) > 0 {
		kind = "note"
	}
	return CollectionEntry{Title: asStr(item["desc"]), Uploader: asStr(asMap(item["author"])["nickname"]), URL: "https://www.douyin.com/" + kind + "/" + asStr(item["aweme_id"])}
}

func readDouyinVideos(page *FavoritePage, requests *douyinRequests, call pageCall, eval func(string) (any, error)) error {
	next, idle := 0, 0
	more := true
	for idle < 20 && more && next < 500 {
		if _, err := eval(dyScroll); err != nil {
			return err
		}
		idle++
		for next < len(requests.videos) {
			data := savedResponse(call, requests.videos[next])
			if data == nil {
				break
			}
			if asStr(data["status_code"]) != "0" {
				return errors.New("抖音未返回该收藏夹的内容，请刷新重试")
			}
			more = data["has_more"] == true || asStr(data["has_more"]) == "1"
			for _, item := range asSlice(data["aweme_list"]) {
				page.Entries = append(page.Entries, douyinEntry(asMap(item)))
			}
			next++
			idle = 0
		}
	}
	if next == 0 {
		return errors.New("抖音没有返回匹配该收藏夹的内容，请刷新重试")
	}
	page.Entries = normalizeSavedItems("douyin.com", page.Entries)
	page.Partial = more
	return nil

}
