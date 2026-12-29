const CACHE_NAME = 'vinylvault-shell-v3';

self.addEventListener('install', (event) => {
  self.skipWaiting();
  event.waitUntil(
    caches.open(CACHE_NAME).then((cache) =>
      cache.addAll(['/manifest.webmanifest', '/icon-192.png', '/icon-512.png'])
    ).catch(() => {})
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys().then((keys) =>
      Promise.all(keys.filter((k) => k !== CACHE_NAME).map((k) => caches.delete(k)))
    ).then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url);
  // Fremde Adressen (z. B. Cover von i.discogs.com) nie anfassen: Der Browser
  // lädt sie selbst. Ein fetch() aus dem Service Worker fiele unter
  // connect-src 'self' der CSP und würde blockiert.
  if (url.origin !== self.location.origin) {
    return;
  }
  // Always bypass cache for API calls and non-GET requests
  if (event.request.method !== 'GET' || url.pathname.startsWith('/api/')) {
    return;
  }

  // Always network-first with no-store for HTML navigation so new builds never reference stale CSS/JS hashes
  if (event.request.mode === 'navigate' || url.pathname === '/' || url.pathname === '/index.html') {
    event.respondWith(
      fetch(event.request, { cache: 'no-store' }).catch(() => caches.match('/'))
    );
    return;
  }

  event.respondWith(
    fetch(event.request)
      .then((res) => {
        if (res && res.status === 200) {
          const ct = res.headers.get('content-type') || '';
          // Guard against caching HTML fallback under JS/CSS URLs
          if (!(url.pathname.startsWith('/assets/') && ct.includes('text/html'))) {
            const clone = res.clone();
            caches.open(CACHE_NAME).then((cache) => cache.put(event.request, clone)).catch(() => {});
          }
        }
        return res;
      })
      .catch(() => caches.match(event.request))
  );
});
