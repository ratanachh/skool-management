const CACHE_NAME = 'skool-pwa-__BUILD_VERSION__';
const OFFLINE_LANGS = ['en', 'km'];
const offlineURL = (lang) => '/offline?lang=' + lang;

const PRECACHE_URLS = [
  ...OFFLINE_LANGS.map(offlineURL),
  '/static/css/output.css',
  '/static/js/app.js',
  '/static/js/pwa.js',
  '/static/icons/icon-192.png',
  '/static/icons/icon-512.png',
  '/static/icons/icon-512-maskable.png',
  '/static/icons/apple-touch-icon.png',
];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE_NAME)
      // cache: 'reload' fetches from the server, never a copy the browser kept from an older release.
      .then((cache) => cache.addAll(PRECACHE_URLS.map((url) => new Request(url, { cache: 'reload' }))))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

// The offline page in the user's language: the skool_lang cookie where the browser lets a worker
// read it, else the browser's language.
async function offlinePage() {
  let lang = '';
  try {
    if (self.cookieStore) {
      const cookie = await self.cookieStore.get('skool_lang');
      lang = cookie ? cookie.value : '';
    }
  } catch {}
  if (!OFFLINE_LANGS.includes(lang)) {
    lang = (self.navigator.language || '').toLowerCase().startsWith('km') ? 'km' : 'en';
  }
  return caches.match(offlineURL(lang));
}

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (req.headers.get('HX-Request')) return;
  if (
    url.pathname.startsWith('/api/') ||
    url.pathname === '/login' ||
    url.pathname === '/logout' ||
    url.pathname === '/manifest.webmanifest' ||
    url.pathname === '/sw.js'
  ) {
    return;
  }

  // Never cache navigation HTML; serve the offline page only when offline.
  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req).catch(() => offlinePage())
    );
    return;
  }

  // Serve precached /static/ assets only; no runtime caching of other paths.
  if (url.pathname.startsWith('/static/')) {
    event.respondWith(
      caches.match(req).then((cached) => cached || fetch(req))
    );
  }
});

// Drop every cache except the static precache on logout.
self.addEventListener('message', (event) => {
  if (!event.data || event.data.type !== 'CLEAR_CACHES') return;
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k))))
      .then(() => {
        if (event.ports && event.ports[0]) {
          event.ports[0].postMessage({ cleared: true });
        }
      })
  );
});

// Push: the payload is the notification service's fixed, localized text and a relative
// URL (api-contract I2-C6). The worker fetches nothing and caches nothing for it.
const PUSH_ICON = '/static/icons/icon-192.png';

// safeAppPath keeps only a same-origin path ("/..." but not "//" or "/\"); anything else opens "/".
function safeAppPath(value) {
  if (typeof value !== 'string' || !value.startsWith('/') || value.startsWith('//') || value.startsWith('/\\')) {
    return '/';
  }
  try {
    const url = new URL(value, self.location.origin);
    if (url.origin !== self.location.origin) return '/';
    return url.pathname + url.search + url.hash;
  } catch {
    return '/';
  }
}

function pushPayload(event) {
  if (!event.data) return null;
  try {
    const data = event.data.json();
    if (!data || typeof data.title !== 'string' || data.title === '') return null;
    return {
      type: typeof data.type === 'string' ? data.type : '',
      title: data.title,
      body: typeof data.body === 'string' ? data.body : '',
      url: safeAppPath(data.url),
    };
  } catch {
    return null;
  }
}

self.addEventListener('push', (event) => {
  const payload = pushPayload(event);
  if (!payload) return;
  event.waitUntil(
    self.registration.showNotification(payload.title, {
      body: payload.body,
      icon: PUSH_ICON,
      badge: PUSH_ICON,
      tag: payload.type || undefined,
      data: { url: payload.url },
    })
  );
});

// A tap opens the notification's page: in a window of this app if one is open, else a new one.
// Before sign-in the page itself sends the person to the login page.
self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const path = safeAppPath(event.notification.data && event.notification.data.url);
  const target = new URL(path, self.location.origin).href;
  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windows) => {
      const own = windows.find((w) => new URL(w.url).origin === self.location.origin);
      if (own && typeof own.navigate === 'function') {
        // Navigate first: focus is best effort and must not stop the page from opening.
        return own
          .navigate(target)
          .then((w) => (w || own).focus().catch(() => {}))
          .catch(() => self.clients.openWindow(target));
      }
      return self.clients.openWindow(target);
    })
  );
});
