// Notifications on this device (S-NOTIF): the profile menu item, the settings page and
// sign-out. The page renders every state hidden; this script shows the one that fits, by
// data-notif-when. It asks the browser for permission only inside a tap on "Turn on notifications"
// (iOS rule), never on page load. Every call stays on this site: /<role>/notifications routes, and
// the gateway proxy for the public key.
(() => {
  const TOAST_MS = 3000;
  const READY_MS = 3000;

  let registration = null;
  let publicKey = null; // Uint8Array once loaded
  let keyUnavailable = false; // push is turned off on the server (503)

  const scopes = () => Array.from(document.querySelectorAll('[data-notif-scope]'));
  const baseOf = (el) => (el && el.closest('[data-notif-base]') ? el.closest('[data-notif-base]').getAttribute('data-notif-base') : '');

  const isStandalone = () =>
    window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
  const isIOS = () => {
    const ua = window.navigator.userAgent || '';
    return /iPad|iPhone|iPod/.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
  };
  const pushSupported = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window;

  const urlBase64ToUint8Array = (value) => {
    const padded = (value + '='.repeat((4 - (value.length % 4)) % 4)).replace(/-/g, '+').replace(/_/g, '/');
    const raw = window.atob(padded);
    const out = new Uint8Array(raw.length);
    for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
    return out;
  };

  // send posts a form to this site; it never throws, a network failure is a failed answer.
  const send = (base, method, path, fields) =>
    fetch(base + path, {
      method,
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' },
      body: new URLSearchParams(fields),
    }).catch(() => ({ ok: false, status: 0 }));

  const readyRegistration = () => {
    if (registration) return Promise.resolve(registration);
    return Promise.race([
      navigator.serviceWorker.ready,
      new Promise((resolve) => setTimeout(() => resolve(null), READY_MS)),
    ]).then((reg) => {
      registration = reg || null;
      return registration;
    });
  };

  // loadKey reads the VAPID public key from the notification service through this site's
  // gateway proxy. 503 means push is turned off there.
  const loadKey = async () => {
    if (publicKey || keyUnavailable) return;
    let res;
    try {
      res = await fetch('/api/v1/notification/push/public-key', {
        credentials: 'same-origin',
        headers: { Accept: 'application/json' },
      });
    } catch {
      return;
    }
    if (res.status === 503) {
      keyUnavailable = true;
      return;
    }
    if (!res.ok) return;
    try {
      const body = await res.json();
      const key = body && body.data && body.data.public_key;
      if (key) publicKey = urlBase64ToUint8Array(key);
    } catch {}
  };

  // computeState says which item fits this browser and device.
  const computeState = async () => {
    if (!pushSupported()) return isIOS() && !isStandalone() ? 'ios' : 'unsupported';
    if (Notification.permission === 'denied') return 'blocked';
    const reg = await readyRegistration();
    if (!reg || !reg.pushManager) return 'unsupported';
    const sub = await reg.pushManager.getSubscription();
    if (sub && Notification.permission === 'granted') return 'on';
    // Loaded now, so that the tap can subscribe at once (Safari wants the call inside the tap).
    await loadKey();
    return keyUnavailable ? 'unavailable' : 'turn-on';
  };

  const apply = (state) => {
    scopes().forEach((scope) => {
      scope.setAttribute('data-notif-state', state);
      scope.querySelectorAll('[data-notif-when]').forEach((el) => {
        el.classList.toggle('hidden', !el.getAttribute('data-notif-when').split(' ').includes(state));
      });
    });
  };

  const refresh = async () => {
    if (!scopes().length) return;
    let state = 'unsupported';
    try {
      state = await computeState();
    } catch {}
    apply(state);
  };

  const showError = (box, shown) => {
    if (!box) return;
    box.querySelectorAll('[data-notif-error]').forEach((el) => el.classList.toggle('hidden', !shown));
  };

  let toastTimer = null;
  const toast = (kind) => {
    const el = document.querySelector('[data-notif-toast]');
    if (!el) return;
    el.textContent = el.getAttribute('data-msg-' + kind) || '';
    el.classList.remove('hidden');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), TOAST_MS);
  };

  // subscribe runs inside the tap. With the worker and the key already loaded, the first thing it
  // awaits is the browser's own permission prompt.
  const subscribe = async (button) => {
    const scope = button.closest('[data-notif-scope]');
    const base = baseOf(button);
    showError(scope, false);
    button.disabled = true;
    try {
      let sub;
      try {
        const reg = registration || (await readyRegistration());
        if (!publicKey) await loadKey();
        if (keyUnavailable) {
          apply('unavailable');
          return;
        }
        if (!reg || !publicKey) throw new Error('not ready');
        sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: publicKey });
      } catch {
        if ('Notification' in window && Notification.permission === 'denied') {
          apply('blocked');
        } else {
          showError(scope, true);
        }
        return;
      }
      const json = sub.toJSON();
      const res = await send(base, 'POST', '/subscription', {
        endpoint: json.endpoint || sub.endpoint,
        p256dh: (json.keys && json.keys.p256dh) || '',
        auth: (json.keys && json.keys.auth) || '',
      });
      if (!res.ok) {
        // The browser keeps the permission: the next tap retries without a prompt.
        try {
          await sub.unsubscribe();
        } catch {}
        showError(scope, true);
        apply('turn-on');
        return;
      }
      apply('on');
      toast('on');
    } finally {
      button.disabled = false;
    }
  };

  // unsubscribe turns notifications off on this device; the choices per event stay.
  const unsubscribe = async (button) => {
    const scope = button.closest('[data-notif-scope]');
    showError(scope, false);
    button.disabled = true;
    try {
      const reg = await readyRegistration();
      const sub = reg ? await reg.pushManager.getSubscription() : null;
      if (sub) {
        const res = await send(baseOf(button), 'DELETE', '/subscription', { endpoint: sub.endpoint });
        if (!res.ok) {
          showError(scope, true);
          return;
        }
        try {
          await sub.unsubscribe();
        } catch {}
      }
      await refresh();
      toast('off');
    } finally {
      button.disabled = false;
    }
  };

  const savePreference = async (input) => {
    const box = input.closest('[data-notif-prefs]');
    const wanted = input.checked;
    showError(box, false);
    input.disabled = true;
    const res = await send(baseOf(input), 'PUT', '/preferences', {
      event: input.getAttribute('data-notif-pref'),
      enabled: String(wanted),
    });
    input.disabled = false;
    if (!res.ok) {
      input.checked = !wanted;
      showError(box, true);
      return;
    }
    toast('saved');
  };

  // prepareLogout runs before the sign-out form is sent: it puts this device's endpoint in the form,
  // so the server deletes the subscription before the device is cleared, and ends it in the browser.
  const prepareLogout = async (form) => {
    if (!pushSupported()) return;
    const reg = registration || (await navigator.serviceWorker.getRegistration('/'));
    if (!reg || !reg.pushManager) return;
    const sub = await reg.pushManager.getSubscription();
    if (!sub) return;
    let input = form.querySelector('input[name="push_endpoint"]');
    if (!input) {
      input = document.createElement('input');
      input.type = 'hidden';
      input.name = 'push_endpoint';
      form.appendChild(input);
    }
    input.value = sub.endpoint;
    try {
      await sub.unsubscribe();
    } catch {}
  };
  window.skoolPush = { prepareLogout };

  document.addEventListener('click', (e) => {
    const on = e.target.closest('[data-notif-subscribe]');
    if (on) {
      subscribe(on);
      return;
    }
    const off = e.target.closest('[data-notif-unsubscribe]');
    if (off) {
      unsubscribe(off);
      return;
    }
    const toggle = e.target.closest('[data-notif-toggle]');
    if (toggle) {
      const scope = toggle.closest('[data-notif-scope]');
      const panel = scope && scope.querySelector('[data-notif-panel="' + toggle.getAttribute('data-notif-toggle') + '"]');
      if (panel) {
        const open = panel.classList.toggle('hidden') === false;
        toggle.setAttribute('aria-expanded', String(open));
      }
      return;
    }
    if (e.target.closest('[data-notif-ios-add]')) {
      document.querySelectorAll('[data-pwa-ios-hint]').forEach((el) => el.classList.remove('hidden'));
    }
  });

  document.addEventListener('change', (e) => {
    const input = e.target.closest('[data-notif-pref]');
    if (input) savePreference(input);
  });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', refresh);
  } else {
    refresh();
  }
  // Boosted links swap the page without a load event.
  document.addEventListener('htmx:after:settle', refresh);
})();
