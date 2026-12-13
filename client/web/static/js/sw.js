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
