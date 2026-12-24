// Shared by the paired extension and Sift's temporary browser.
// Read visible saved items, never a profile's default posts or likes feed.
async function savedPage(site, key) {
  if (location.protocol !== 'https:' || ![site, 'www.' + site].includes(location.host) || !document.body)
    return { waiting: true };
  const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
  const visible = el => el && el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden';
  const all = (selector, root = document) => [...root.querySelectorAll(selector)].filter(visible);
  const text = el => (el?.innerText || el?.title || el?.getAttribute('aria-label') || el?.querySelector('img')?.alt || '').trim();
  const waitFor = async (fn, count = 36) => {
    for (let i = 0; i < count; i++) {
      const found = fn();
      if (found) return found;
      await pause(350);
    }
  };
  const path = location.pathname;
  let samePage = () => location.pathname === path && [site, 'www.' + site].includes(location.host);
  const folders = new Map(), items = new Map();
  const fail = { error: '未能确认收藏页，请在账号中心重新登录，检查网站是否需要验证或已更改页面。' };
  const login = { loginRequired: true, error: '当前浏览器未登录此网站，请登录后重试。' };
  if (/\/(login|signin|accounts\/login|i\/jf\/onboarding)(\/|$)/.test(path)) return login;
  if (/\/(challenge|captcha)(\/|$)/.test(path)) return fail;
  const folder = (id, name) => {
    if (id && !folders.has(id)) folders.set(id, { key: id, label: (name || id).slice(0, 160) });
  };
  let last;
  const item = (a, name, link = a.href) => {
    last = a;
    if (!items.has(link)) items.set(link, { url: link, title: (name || text(a)).slice(0, 240) });
  };
  let title = '', activeSource = key, scan, ready = () => true;
  const yt = site === 'youtube.com', ig = site === 'instagram.com', x = site === 'x.com';
  if (yt) {
    if (!key) {
      if (path !== '/feed/playlists') return { waiting: true };
      title = 'playlists';
      scan = () => {
        for (const a of all('ytd-browse a[href*="list="], main a[href*="list="], yt-lockup-view-model a[href*="list="], ytd-grid-playlist-renderer a[href*="list="]')) {
          last = a;
          const id = new URL(a.href).searchParams.get('list');
          if (!id || /^(WL|LL|RD)/.test(id) || !/^\/(playlist|watch|shorts\/)/.test(a.pathname)) continue;
          const card = a.closest('ytd-rich-item-renderer,ytd-grid-playlist-renderer,yt-lockup-view-model,.yt-lockup-view-model');
          folder(id, text(card?.querySelector('h3,#video-title,#title')) || text(a));
          last = a;
        }
      };
    } else {
      if (path !== '/playlist' || new URL(location.href).searchParams.get('list') !== key) return fail;
      scan = () => {
        title = text(document.querySelector('ytd-playlist-header-renderer h1,yt-page-header-renderer h1,ytd-browse h1')) || document.title.replace(/ - YouTube$/, '');
        for (const a of all('ytd-playlist-video-renderer a[href], ytd-playlist-video-list-renderer a[href], ytd-browse yt-lockup-view-model a[href], main a[href*="list="]')) {
          const url = new URL(a.href);
          const list = url.searchParams.get('list');
          const row = a.closest('ytd-playlist-video-renderer,yt-lockup-view-model');
          if (list && list !== key || !list && !a.closest('ytd-playlist-video-renderer,ytd-playlist-video-list-renderer')) continue;
          const video = url.pathname === '/watch' ? url.searchParams.get('v') : url.pathname.match(/^\/(?:shorts|live)\/([\w-]+)\/?$/)?.[1];
          if (!video || url.origin !== location.origin) continue;
          const name = text(row?.querySelector('#video-title,h3')) || text(a);
          if (/^\[(?:Private video|Deleted video|私人视频|已删除的视频)\]$/i.test(name)) continue;
          item(a, name, 'https://www.youtube.com/watch?v=' + video);
        }
      };
    }
  } else if (site === 'douyin.com') {
    if (path !== '/user/self') return fail;
    const tab = label => all('[role="tab"]').find(el => text(el) === label);
    const selected = label => tab(label)?.getAttribute('aria-selected') === 'true';
    if (!await waitFor(() => selected('收藏'))) return /未登录|登录后|登录抖音/.test(document.body.innerText) ? login : fail;
    const cards = () => all('ul[data-e2e="scroll-list"]').flatMap(ul => [...ul.children]);
    const videos = () => cards().flatMap(li => [...li.querySelectorAll('a[href*="/video/"],a[href*="/note/"],a[href*="/slides/"]')]);
    const label = li => text(li.querySelector('p'));
    folder('all', '全部收藏');
    if (key !== 'all') {
      const button = await waitFor(() => tab('收藏夹'));
      if (!button) return fail;
      if (!selected('收藏夹')) button.click();
      if (!await waitFor(() => selected('收藏夹'))) return fail;
      const names = () => cards().filter(li => !li.querySelector('a[href]') && label(li));
      await waitFor(() => names().length, 12);
      if (key) {
        const matches = names().filter(li => 'folder:' + label(li) === key);
        if (matches.length !== 1) return {error:'无法唯一定位抖音收藏夹，请检查重名或重命名后重新选择。'};
        title = label(matches[0]);
        matches[0].querySelector('p').click();
        if (!await waitFor(() => videos().length && !names().length)) return fail;
      } else {
        scan = () => {
          for (const li of names()) {
            folder('folder:' + label(li), label(li));
            last = li;
          }
        };
      }
    } else title = '全部收藏';
    ready = () => selected('收藏') && (key === 'all' ? !selected('收藏夹') : selected('收藏夹'));
    if (key) scan = () => {
      for (const a of videos()) item(a, label(a.closest('li')));
    };
  } else if (ig) {
    if (path === '/') {
      const profile = await waitFor(() => all('a[href]').find(a => /^\/[\w.]+\/$/.test(a.pathname) &&
        (a.querySelector('img[alt*="profile picture" i],img[alt*="头像"],img[alt*="大頭貼"]') || /^(Profile|个人主页|个人资料|個人檔案)$/i.test(text(a)))));
      return profile ? { next: profile.pathname + 'saved/' } : document.querySelector('input[type="password"]') ? login : fail;
    }
    if (!/^\/[\w.]+\/saved\//.test(path) || (key && path.replace(/\/$/, '') !== key.replace(/\/$/, ''))) return fail;
    scan = () => {
      if (!key) {
        for (const a of all('main a[href*="/saved/"]')) {
          if (!a.pathname.startsWith(path) || a.pathname === path) continue;
          folder(a.pathname, text(a)); last = a;
        }
      } else {
        title = text(document.querySelector('main h1,main h2')) || document.title;
        for (const a of all('main a[href*="/p/"],main a[href*="/reel/"]')) item(a);
      }
    };
  } else if (x) {
    activeSource = key || 'all';
    const isRoot = activeSource === 'all';
    const current = () => location.pathname.replace(/\/$/, '');
    const oldRoute = isRoot ? '/i/bookmarks' : key.replace(/\/$/, '');
    samePage = () => current() === oldRoute || (isRoot && current() === '/i/history');
    const confirmed = () => {
      if (current() === oldRoute) return true;
      if (!isRoot || current() !== '/i/history') return false;
      return all('main [role="tab"][aria-selected="true"]').some(el =>
        /^(Bookmarks?|书签|書籤|已加入书签|已加入書籤)$/i.test(text(el)) ||
        (el.closest('a')?.pathname === '/i/history' && !/likes|喜欢|喜歡/i.test(text(el))));
    };
    if (!samePage()) return fail;
    const empty = () => /save posts for later|bookmark posts|尚无书签|添加书签|收藏推文|还没有书签|儲存貼文/i.test(document.querySelector('main')?.innerText || '');
    const loaded = await waitFor(() => !samePage() || (confirmed() &&
      (all('main article[data-testid="tweet"]').length || empty())), 370);
    if (/^\/i\/(?:jf\/onboarding|flow\/login)\b/.test(current())) return login;
    if (!loaded || !confirmed()) return {error:'X 未能加载书签，请在浏览器中打开书签，检查当前账号、网络和登录验证。'};
    ready = confirmed;
    if (isRoot) folder('all', '全部书签');
    scan = () => {
      title = activeSource === 'all' ? '全部书签' : text(document.querySelector('main h2'));
      for (const a of all('main a[href^="/i/bookmarks/"]')) folder(a.pathname, text(a));
      for (const article of all('main article[data-testid="tweet"]')) {
        if (article.querySelector('[data-testid="placementTracking"]')) continue;
        const a = article.querySelector('a[href*="/status/"] time')?.closest('a');
        if (a) item(a, text(article.querySelector('[data-testid="tweetText"]')) || text(article));
      }
    };
  } else {
    const red = site === 'xiaohongshu.com', tik = site === 'tiktok.com';
    if ((red && !path.startsWith('/user/profile/')) || (tik && !path.startsWith('/@'))) {
      const me = await waitFor(() => red
        ? all('.user.side-bar-component a[href*="/user/profile/"], a.link-wrapper[href*="/user/profile/"]').find(a => a.closest('.user.side-bar-component') || /^(我|Me|我的)$/i.test(text(a)))
        : all('a[href^="/@"]').find(a => a.matches('[data-e2e="nav-profile"],[data-e2e="profile-icon"]') || a.closest('[data-e2e="nav-profile"]') || /^(主页|主頁|个人主页|个人资料|Profile|個人資料)$/i.test(text(a))));
      if (!me && /登录|登入|log in|sign in/i.test(document.body.innerText)) return login;
      return me ? { next: me.pathname } : fail;
    }
    if (!red && !tik) return fail;
    const tabSelector = red ? '.xhs-user-page-primary-tabs .reds-tab-item,.user-page .reds-tab-item,.reds-tabs-list .reds-tab-item,.user-page [role="tab"],.user-page .tab-item'
      : '[data-e2e="favorites-tab"],[data-e2e="favorite-tab"],[data-e2e="user-tab"] [role="tab"],[role="tab"],[class*="Tab"] span';
    const findTab = () => {
      const match = t => !t.closest('article,section.note-item,[data-e2e="user-post-item"],[data-e2e="feed-active-video"]') && /^(收藏|我的收藏|Favorites?|Favourites?|Saved|已收藏)(?:\s*[\d,.万千k+]+)?$/i.test(text(t));
      return all(tabSelector).find(match) || (tik ? [...document.querySelectorAll(tabSelector)].find(match) : undefined);
    };
    const tab = await waitFor(findTab, 36);
    if (red && !tab) return { error: '小红书未显示个人收藏标签，请检查登录状态或网站验证提示。' };
    const active = el => el?.hasAttribute('aria-selected') ? el.getAttribute('aria-selected') === 'true' :
      !!el?.closest('[aria-selected="true"],[data-state="active"],.active,.selected,.reds-tab-item-active,[class*="TabActive"],[class*="tab-active"],[class*="Selected"]');
    const hasSavedFeed = () => performance.getEntriesByType('resource').some(e =>
      /\/(?:note\/collect\/page|user\/collect\/item_list|user\/collect\/item|user\/collect\/video_list)\b/.test(new URL(e.name).pathname));
    const container = red ? '.user-page .feeds-container:not(.static-layout),.user-page .note-list,.user-page .notes-container'
      : '[data-e2e="user-post-item-list"],[data-e2e="favorites-list"],[class*="VideoFeed"],[role="tabpanel"]:not([hidden],[aria-hidden="true"])';
    const cards = red ? 'a[href*="/explore/"],a[href*="/user/profile/"]'
      : 'a[href*="/video/"],a[href*="/photo/"]';
    const savedList = '[data-e2e="favorites-item-list"],[data-e2e="favorites-list"]';
    const links = () => {
      if (tik && active(findTab())) {
        // The video thumbnail in a background tab may have no layout box.
        // Read links in the dedicated saved list only, even if posts remain mounted.
        const lists = [...document.querySelectorAll(savedList)].filter(el => !el.closest('[hidden],[aria-hidden="true"]'));
        if (lists.length) return lists.flatMap(el => [...el.querySelectorAll(cards)]);
      }
      return all(container).flatMap(root => all(cards, root));
    };
    const previous = new Set(links().map(a => a.href));
    const wasActive = active(tab);
    if (!tab && !hasSavedFeed()) return fail;
    // The initial HTML can contain inert tabs before the SPA mounts.
    // Re-resolve after hydration. A previously clicked node may have been replaced.
    const selected = () => active(findTab()) || (red && hasSavedFeed());
    for (let attempt = 0; attempt < 4 && !selected(); attempt++) {
      findTab()?.click();
      await waitFor(selected, 9);
    }
    if (!selected()) return { error: '网站未能切换到收藏列表，请刷新后重试。' };
    await pause(1100);
    activeSource = key || 'all';
    title = '全部收藏';
    folder('all', title);
    const controls = () => all('[data-e2e*="collection-item"],[data-e2e*="folder-item"],.album-item,.collection-item,.folder-item,[class*="CollectionItem"],[class*="FolderItem"],[class*="AlbumItem"]')
      .filter(el => !el.matches('a[href*="/video/"],a[href*="/note/"]') && !el.querySelector(cards) && text(el));
    const name = el => text(el).split('\n')[0].trim();
    const folderKey = el => 'folder:' + (el.dataset.id || el.dataset.collectionId || name(el));
    for (const el of controls()) folder(folderKey(el), name(el));
    if (key && key !== 'all') {
      const matches = controls().filter(el => folderKey(el) === key);
      if (matches.length !== 1) return { error: '未找到唯一匹配的收藏夹，请重新选择。' };
      const el = matches[0];
      title = name(el);
      el.click();
      if (!await waitFor(() => active(el) || all('h1,h2,[role="heading"],.album-title,.folder-title').some(h => text(h) === title))) return fail;
      await pause(1000);
    }
    ready = () => selected() || (key && key !== 'all' && all('h1,h2').some(h => text(h) === title));
    scan = () => {
      for (const a of links()) {
        if (red && !a.pathname.match(/^\/(explore\/|user\/profile\/[^/]+\/)[\w-]+/)) continue;
        if (!wasActive && previous.has(a.href) && !(tik && a.closest(savedList))) continue;
        item(a, text(a.closest('section.note-item,[data-e2e="user-post-item"],li')?.querySelector('.title,[data-e2e="user-post-item-desc"]')));
      }
    };
  }
  // Collect each viewport before scrolling so virtualized timelines are retained.
  let idle = 0, partial = true, previousScroll = -1;
  const deadline = Date.now() + 100000;
  while (Date.now() < deadline && items.size < 10000) {
    if (!samePage() || !ready()) return {error:'收藏页发生跳转，请刷新后重试。'};
    const before = items.size + folders.size;
    scan();
    idle = items.size + folders.size === before ? idle + 1 : 0;
    if (site === 'douyin.com') {
      // A page of already mounted rows can span several viewports.
      // Only count idle polls after reaching the end of the scroll area.
      let panel = last?.closest('ul');
      while (panel && !(panel.scrollHeight > panel.clientHeight && /auto|scroll/.test(getComputedStyle(panel).overflowY))) panel = panel.parentElement;
      if (panel) {
        if (Math.abs(panel.scrollTop - previousScroll) > 1) idle = 0;
        previousScroll = panel.scrollTop;
        const mounted = last.closest('ul').children.length;
        const step = mounted >= 35 && mounted >= items.size ? panel.clientHeight * 2 : panel.clientHeight * 0.85;
        panel.scrollTop += Math.ceil(step);
      } else last?.scrollIntoView({ block: 'end', behavior: 'instant' });
    } else if (site === 'xiaohongshu.com') {
      // The last card in a masonry grid need not be in the longest column.
      // Drive the page's own infinite loader even when cards are recycled.
      const panel = document.querySelector('.user-page');
      if (panel && panel.scrollHeight > panel.clientHeight) panel.scrollTop = panel.scrollHeight;
      window.scrollTo(0, document.documentElement.scrollHeight);
    } else {
      last?.scrollIntoView({ block: 'end', behavior: 'instant' });
      if (!last || document.scrollingElement.scrollHeight > innerHeight) window.scrollBy(0, innerHeight * 0.85);
    }
    const loaded = items.size || (!activeSource && folders.size);
    const idleLimit = loaded ? (site === 'douyin.com' && activeSource ? 9 : 5) :
      yt && !last ? 55 : site === 'tiktok.com' ? 30 : 14;
    if (idle >= idleLimit) {
      partial = false;
      break;
    }
    await pause(650);
  }
  if (yt && !key && !folders.size && !document.querySelector('#avatar-btn img, ytd-topbar-menu-button-renderer #avatar-btn') && !last)
    return {error:'未能打开 YouTube 播放列表，请检查当前频道的登录状态或粘贴列表链接。'};
  if (site === 'tiktok.com' && !items.size && !/暂无收藏|还没有收藏|没有收藏过|尚無收藏|no favorites|no saved videos|haven.t added any (?:videos|favorites)/i.test(document.body.innerText))
    return { incompleteGrid: true, error: 'TikTok 收藏暂未加载完整，请刷新重试或在账号中心登录 TikTok 持久会话。' };
  if (!items.size && activeSource && folders.size <= 1 &&
      !/暂无|没有收藏|还没有|尚无|沒有|empty|nothing saved|no (videos|posts|favorites)|save posts for later|bookmark posts|尚无书签|收藏推文|还没有书签|儲存貼文|添加书签/i.test(document.body.innerText)) return fail;
  return { sources: [...folders.values()], activeSource, title: title || key, entries: [...items.values()], partial };
}
