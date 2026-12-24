// Read the signed-in user's own navigation/profile controls. Never use a feed
// author's name, a login input, browser storage or a page's account list.
async function siteProfile(site, quick = false) {
  if (location.protocol !== 'https:' || ![site, 'www.' + site].includes(location.hostname)) return '';
  const q = selector => document.querySelector(selector);
  const text = selector => q(selector)?.innerText?.trim().split('\n')[0] || '';
  const join = (...parts) => [...new Set(parts.filter(Boolean))].join(' · ').slice(0, 140);
  const pause = () => new Promise(resolve => setTimeout(resolve, 500));
  const youtubeAccount = () => {
    const header = q('ytd-active-account-header-renderer,yt-account-header-renderer') || q('ytd-multi-page-menu-renderer #header');
    const name = header?.querySelector('#account-name')?.innerText?.trim();
    const handle = header?.innerText?.match(/(?:^|\s)(@[^\s@]+)/)?.[1];
    if (name && !name.includes('@')) return join(name, handle);
    // The new account sheet has no #account-name. Only trust the header
    // enclosing the signed-in user's channel action, never a playlist author.
    for (const link of document.querySelectorAll('a[href^="/@"],a[href^="/channel/"],a[href^="https://www.youtube.com/@"]')) {
      if (!link.getClientRects().length || link.closest('ytd-browse,main') ||
          !/^(查看(?:你|您)?的?频道|查看(?:你|您)?的?頻道|你的频道|你的頻道|(?:view )?your channel)$/i.test((link.innerText || link.getAttribute('aria-label') || '').trim())) continue;
      for (let el = link.parentElement; el && el !== document.body; el = el.parentElement) {
        const lines = (el.innerText || '').split('\n').map(s => s.trim()).filter(Boolean);
        if (lines.length > 12) break;
        const index = lines.findIndex(s => /^@[^\s@]+$/.test(s));
        if (index < 0) continue;
        const label = lines[index - 1];
        return join(label && !label.includes('@') ? label : '', lines[index]);
      }
    }
    return handle || '';
  };
  for (let i = 0; i < (quick ? 1 : site === 'youtube.com' ? 26 : 80); i++) {
    let value = '';
    switch (site) {
      case 'x.com': {
        const nav = q('[data-testid="SideNav_AccountSwitcher_Button"]');
        const user = q('a[data-testid="AppTabBar_Profile_Link"]')?.pathname.match(/^\/(\w+)\/?$/)?.[1];
        const handle = user ? '@' + user : nav?.innerText.match(/@\w+/)?.[0];
        if (handle) value = join(nav?.innerText.trim().split('\n')[0], handle);
        break;
      }
      case 'youtube.com': {
        value = youtubeAccount();
        if (!value && location.pathname === '/account' && (quick || i >= 6)) {
          const channel = text('ytd-channel-options-renderer #channel-info-text #name');
          if (channel && !channel.includes('@')) value = channel;
        }
        const avatar = q('#avatar-btn img')?.closest('button,#avatar-btn') ||
          q('button#avatar-btn,#avatar-btn button,button[aria-label="账号菜单"],button[aria-label="帳戶選單"],button[aria-label="Account menu" i],#avatar-btn');
        if (!value && avatar && i % 4 === 0 && avatar.getAttribute('aria-expanded') !== 'true' &&
            !q('ytd-multi-page-menu-renderer,yt-account-header-renderer')?.getClientRects().length) avatar.click();
        break;
      }
      case 'xiaohongshu.com': {
        const me = q('.user.side-bar-component a[href*="/user/profile/"]');
        if (location.pathname.startsWith('/user/profile/') && me?.pathname === location.pathname) {
          value = join(text('.user-page .user-name, .user-page .user-nickname'), text('.user-page .user-redId, .user-page .user-red-id'));
        }
        if (!value && me && (quick || i > 6 || !location.pathname.startsWith('/user/profile/'))) value = me.pathname.split('/')[3];
        break;
      }
      case 'douyin.com': {
        const id = document.body?.innerText.match(/抖音号[：:]\s*([^\s]+)/)?.[1];
        if (location.pathname === '/user/self' && id)
          value = join(text('[data-e2e="user-info"] h1'), '抖音号 ' + id);
        break;
      }
      case 'weibo.com': {
        const own = q('.woo-tab-nav a[href^="/u/"],header a[href^="/u/"],[class*="Nav_main"] a[href^="/u/"],[class*="Nav_wrap"] a[href^="/u/"]');
        const uid = own?.pathname.match(/^\/u\/(\d+)$/)?.[1];
        if (uid) value = join(own.title || own.querySelector('img')?.alt, 'UID ' + uid);
        break;
      }
      case 'instagram.com': {
        const a = [...document.querySelectorAll('a[href]')].find(el => /^\/[\w.]+\/$/.test(el.pathname) &&
          el.querySelector('img[alt*="profile picture" i],img[alt*="头像"],img[alt*="大頭貼"]') && !el.closest('article'));
        if (a) value = '@' + a.pathname.split('/')[1];
        break;
      }
      case 'tiktok.com': {
        const me = [...document.querySelectorAll('a[href^="/@"]')].find(a =>
          a.matches('[data-e2e="nav-profile"],[data-e2e="profile-icon"]') || a.closest('[data-e2e="nav-profile"]') ||
          /^(主页|主頁|个人主页|个人资料|Profile|個人資料)$/i.test((a.innerText || a.getAttribute('aria-label') || '').trim()));
        value = me?.pathname.split('/')[1];
        break;
      }
      case 'reddit.com':
        value = text('#user-drawer-button [data-testid="username"],#user-drawer-button [slot="title"]');
        break;
      case 'twitch.tv':
        value = q('[data-a-target="user-menu-toggle"] img')?.alt;
        break;
      case 'facebook.com':
        value = text('a[aria-label="Your profile"],a[aria-label="你的个人主页"]');
        break;
      case 'kuaishou.com':
        value = text('header .user-name,.header-user .name,.user-avatar .name');
        break;
      case 'vimeo.com':
        value = q('header [aria-label="Profile"] img')?.alt;
        break;
      default: return '';
    }
    if (value) return value.slice(0, 140);
    if (!quick) await pause();
  }
  return '';
}
