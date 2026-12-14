(() => {
  if ('serviceWorker' in navigator) {
    window.addEventListener('load', () => {
      navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {});
    });
  }

  let deferredPrompt = null;
  const IOS_HINT_DISMISSED_KEY = 'skool_ios_a2hs_dismissed';

  const isStandalone = () =>
    window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;

  const isIOSSafari = () => {
    const ua = window.navigator.userAgent || '';
    const isIOS = /iPad|iPhone|iPod/.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
    const isSafari = /Safari/.test(ua) && !/CriOS|FxiOS|EdgiOS/.test(ua);
    return isIOS && isSafari;
  };

  window.addEventListener('beforeinstallprompt', (e) => {
    e.preventDefault();
    deferredPrompt = e;
    document.querySelectorAll('[data-pwa-install]').forEach((el) => {
      el.classList.remove('hidden');
    });
  });

  document.addEventListener('click', (e) => {
    const installBtn = e.target.closest('[data-pwa-install]');
    if (installBtn && deferredPrompt) {
      deferredPrompt.prompt();
      deferredPrompt.userChoice.finally(() => {
        deferredPrompt = null;
        document.querySelectorAll('[data-pwa-install]').forEach((el) => el.classList.add('hidden'));
      });
      return;
    }

    const dismissBtn = e.target.closest('[data-pwa-ios-dismiss]');
    if (dismissBtn) {
      try {
        localStorage.setItem(IOS_HINT_DISMISSED_KEY, '1');
      } catch {}
      document.querySelectorAll('[data-pwa-ios-hint]').forEach((el) => el.classList.add('hidden'));
    }
  });

  window.addEventListener('DOMContentLoaded', () => {
    if (isStandalone()) {
      document.addEventListener('click', (e) => {
        const link = e.target.closest('a[href]');
        if (!link) return;
        try {
          const url = new URL(link.href, window.location.origin);
          if (url.origin !== window.location.origin) {
            link.setAttribute('target', '_blank');
            link.setAttribute('rel', 'noopener');
          }
        } catch {}
      }, true);
    } else if (isIOSSafari()) {
      let dismissed = false;
      try {
        dismissed = localStorage.getItem(IOS_HINT_DISMISSED_KEY) === '1';
      } catch {}
      if (!dismissed) {
        document.querySelectorAll('[data-pwa-ios-hint]').forEach((el) => {
          el.classList.remove('hidden');
        });
      }
    }
  });

  // Before logout submits, tell the service worker to drop non-precache caches.
  const clearWorkerCaches = () => {
    if (!('serviceWorker' in navigator)) return Promise.resolve();
    const ctrl = navigator.serviceWorker.controller;
    if (!ctrl) return Promise.resolve();
    return new Promise((resolve) => {
      const timer = setTimeout(resolve, 250);
      try {
        const ch = new MessageChannel();
        ch.port1.onmessage = () => {
          clearTimeout(timer);
          resolve();
        };
        ctrl.postMessage({ type: 'CLEAR_CACHES' }, [ch.port2]);
      } catch {
        clearTimeout(timer);
        resolve();
      }
    });
  };

  // Puts this device's push subscription in the sign-out form (notifications.js), so the server deletes
  // it before the device is cleared. Bounded: sign-out never waits on it for long.
  const removePushSubscription = (form) => {
    if (!window.skoolPush || typeof window.skoolPush.prepareLogout !== 'function') return Promise.resolve();
    return Promise.race([
      Promise.resolve().then(() => window.skoolPush.prepareLogout(form)).catch(() => {}),
      new Promise((resolve) => setTimeout(resolve, 1500)),
    ]);
  };

  document.addEventListener('submit', (e) => {
    const form = e.target.closest('form[hx-post="/logout"], form[action="/logout"]');
    if (!form || form.dataset.swCleared === '1') return;
    if (!('serviceWorker' in navigator)) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    removePushSubscription(form).then(clearWorkerCaches).finally(() => {
      form.dataset.swCleared = '1';
      if (typeof form.requestSubmit === 'function') {
        form.requestSubmit();
      } else {
        form.submit();
      }
    });
  }, true);
})();
