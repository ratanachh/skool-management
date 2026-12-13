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
      document.querySelectorAll('[data-pwa-standalone-signout]').forEach((el) => {
        el.classList.remove('hidden');
      });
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
})();
