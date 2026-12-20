// Application specific JavaScript (Alpine Stores, HTMX events, etc.)

function registerAlpineStores() {
    if (typeof Alpine === 'undefined') return;

    if (!Alpine.store('app')) {
        Alpine.store('app', {
            init() {
                console.log('Alpine.js initialized in skool-web');
            }
        });
    }

    if (!Alpine.store('auth')) {
        Alpine.store('auth', {
            refreshTimer: null,
            isRefreshing: false,

            init() {
                // Do not run background refresh on auth/login pages
                if (window.location.pathname.startsWith('/login')) {
                    return;
                }

                // Proactively refresh at 80% interval and on window focus/tab restore
                this.scheduleNextRefresh(15 * 60); // default to 15 min if unknown initially

                document.addEventListener('visibilitychange', () => {
                    if (document.visibilityState === 'visible') {
                        this.refreshToken();
                    }
                });
            },

            scheduleNextRefresh(expiresInSeconds) {
                if (this.refreshTimer) {
                    clearTimeout(this.refreshTimer);
                }
                // Trigger refresh at 80% of token lifetime, minimum 30 seconds
                const delayMs = Math.max(30000, (expiresInSeconds * 0.8) * 1000);
                this.refreshTimer = setTimeout(() => {
                    this.refreshToken();
                }, delayMs);
            },

            async refreshToken() {
                if (this.isRefreshing || window.location.pathname.startsWith('/login')) {
                    return;
                }
                this.isRefreshing = true;
                try {
                    const res = await fetch('/api/auth/refresh', {
                        method: 'POST',
                        headers: {
                            'Accept': 'application/json'
                        }
                    });

                    if (res.ok) {
                        const data = await res.json();
                        const expiresIn = data.expires_in || 900; // fallback 15 mins
                        this.scheduleNextRefresh(expiresIn);
                        return { success: true, expires_in: expiresIn };
                    } else if (res.status === 401) {
                        // Session completely expired or refresh token invalid
                        if (this.refreshTimer) {
                            clearTimeout(this.refreshTimer);
                        }
                        return { success: false, status: 401 };
                    }
                } catch (err) {
                    console.warn('Background token refresh attempt failed:', err);
                    // Retry in 1 minute on network error
                    this.scheduleNextRefresh(75);
                } finally {
                    this.isRefreshing = false;
                }
            }
        });
    }
}

// Support both alpine:init event and direct registration if Alpine is already loaded
if (typeof window.Alpine !== 'undefined') {
    registerAlpineStores();
} else {
    document.addEventListener('alpine:init', registerAlpineStores);
}

document.addEventListener('htmx:config:request', (event) => {
    // Add custom headers to HTMX requests if needed (e.g., CSRF token)
    // event.detail.ctx.request.headers['X-CSRF-Token'] = ...
});

// ==========================================================================
// Toastify Global Helper Functions
// ==========================================================================
function getToastManager() {
    if (typeof toastify !== 'undefined' && toastify.ToastifyManager) {
        if (!window.toastManager) {
            window.toastManager = new toastify.ToastifyManager('top-center', {
                closeButton: true,
                duration: 2000,
                withProgressBar: true,
                newestOnTop: true,
            });
        }
        return window.toastManager;
    }
    return null;
}

window.showToast = function(isSuccess, message) {
    const mgr = getToastManager();
    if (mgr) {
        if (isSuccess) {
            mgr.success('', message);
        } else {
            mgr.error('', message);
        }
    }
};

window.clearToasts = function() {
    document.querySelectorAll('.noap-toastify-container').forEach(function(el) {
        el.remove();
    });
    window.toastManager = null;
};

// ==========================================================================
// Page behaviour without inline event handlers. The CSP has no 'unsafe-hashes', so an on*=
// attribute never runs: markup names its behaviour in data-* attributes and these listeners act on it.
// They are delegated from the document, so content swapped in by htmx is covered too.
// ==========================================================================

// Asks before saving a stricter 2FA requirement, since it changes how people sign in next time. Listens
// in the capture phase, ahead of htmx: stopping the event here means nothing is sent.
function confirmMFAChange(event, form) {
    const select = form.elements.mfa_enforcement;
    if (!select || select.value === select.dataset.saved || select.value === 'OPTIONAL') return;
    if (window.confirm(select.dataset.confirm)) {
        select.dataset.saved = select.value;
        return;
    }
    event.preventDefault();
    event.stopImmediatePropagation();
}

document.addEventListener('submit', function(event) {
    const form = event.target;
    if (form instanceof HTMLFormElement && form.hasAttribute('data-confirm-mfa')) {
        confirmMFAChange(event, form);
    }
}, true);

// Collects an element's data-detail-* attributes into an event detail, keeping each name as written.
function eventDetail(el) {
    const detail = {};
    for (const attr of el.attributes) {
        if (attr.name.startsWith('data-detail-')) {
            detail[attr.name.slice('data-detail-'.length)] = attr.value;
        }
    }
    return detail;
}

document.addEventListener('click', function(event) {
    if (!(event.target instanceof Element)) return;

    // Language switch: return to the current page once the language is set.
    const langLink = event.target.closest('a[data-lang-switch]');
    if (langLink) {
        langLink.href = '/set-lang?lang=' + encodeURIComponent(langLink.dataset.langSwitch) +
            '&redirect=' + encodeURIComponent(window.location.pathname + window.location.search + window.location.hash);
        return;
    }

    // Opens a page-level dialog: the page listens for the named window event.
    const opener = event.target.closest('[data-window-event]');
    if (opener) {
        window.dispatchEvent(new CustomEvent(opener.dataset.windowEvent, { detail: eventDetail(opener) }));
        return;
    }

    const action = event.target.closest('[data-click-action]');
    if (!action) return;
    switch (action.dataset.clickAction) {
        case 'print':
            window.print();
            break;
        case 'dismiss':
            action.remove();
            break;
        case 'reset-logs-filters':
            if (typeof window.resetLogsFilters === 'function') window.resetLogsFilters();
            break;
    }
});

document.addEventListener('change', function(event) {
    const el = event.target;
    if (!(el instanceof HTMLSelectElement)) return;

    // Loads the page for the chosen value.
    if (el.dataset.navigateTo !== undefined) {
        window.location.href = el.dataset.navigateTo + encodeURIComponent(el.value);
        return;
    }

    // Clears a field of the same form that depends on this choice.
    if (el.dataset.clearsField && el.form) {
        const dependent = el.form.elements.namedItem(el.dataset.clearsField);
        if (dependent) dependent.value = '';
    }
});

// Shows the toast a settings save returns. The partial carries the result in data-toast-* attributes;
// a script inside it would be blocked, since an htmx response has a nonce of its own.
function showPendingToasts(root) {
    if (!root || !root.querySelectorAll) return;
    const found = Array.from(root.querySelectorAll('[data-toast-message]:not([data-toast-shown])'));
    if (root instanceof Element && root.matches('[data-toast-message]:not([data-toast-shown])')) found.unshift(root);
    found.forEach(function(el) {
        el.setAttribute('data-toast-shown', '');
        window.showToast(el.dataset.toastSuccess === 'true', el.dataset.toastMessage);
    });
}

new MutationObserver(function(mutations) {
    mutations.forEach(function(m) { m.addedNodes.forEach(showPendingToasts); });
}).observe(document.documentElement, { childList: true, subtree: true });

document.addEventListener('DOMContentLoaded', function() { showPendingToasts(document); });

// ==========================================================================
// Exam setup: modals and the year -> term filter of the exam forms. Registered as an
// Alpine component so the templ markup stays CSP-safe (ui-spec I2-1.6).
// ==========================================================================
function syncTermSelect(yearSelect) {
    const form = yearSelect.form;
    const termSelect = form && form.querySelector('select[data-term-select]');
    if (!termSelect) return;
    const year = yearSelect.value;
    termSelect.querySelectorAll('optgroup[data-year]').forEach(function(group) {
        const show = year === '' || group.dataset.year === year;
        group.hidden = !show;
        group.disabled = !show;
    });
    const chosen = termSelect.selectedOptions[0];
    if (chosen && chosen.dataset.year && year !== '' && chosen.dataset.year !== year) {
        termSelect.value = '';
    }
}

function registerExamSetup() {
    if (typeof Alpine === 'undefined') return;
    Alpine.data('examSetup', function() {
        return {
            newOpen: false,
            editOpen: false,
            init() {
                this.$el.querySelectorAll('select[data-year-select]').forEach(syncTermSelect);
            },
            openNew() { this.newOpen = true; },
            openEdit() { this.editOpen = true; },
            closeModals() { this.newOpen = false; this.editOpen = false; },
            filterTerms(event) { syncTermSelect(event.target); },
        };
    });
}

if (typeof window.Alpine !== 'undefined') {
    registerExamSetup();
} else {
    document.addEventListener('alpine:init', registerExamSetup);
}

// noticeBoard opens and closes the admin's new-notice modal (ui-spec S-NOTICES).
function registerNoticeBoard() {
    if (typeof Alpine === 'undefined') return;
    Alpine.data('noticeBoard', function() {
        return {
            newOpen: false,
            openNew() { this.newOpen = true; },
            closeModals() { this.newOpen = false; },
        };
    });
}

if (typeof window.Alpine !== 'undefined') {
    registerNoticeBoard();
} else {
    document.addEventListener('alpine:init', registerNoticeBoard);
}

// academicSetup runs the academic setup page's dialogs (ui-spec S-AD-ACADEMIC): one open at a time.
// An edit dialog's fields start from the saved values (their value attributes).
// Focus starts on the first field (Cancel in a confirm), stays inside the dialog and returns to the
// button that opened it.
function registerAcademicSetup() {
    if (typeof Alpine === 'undefined') return;
    Alpine.data('academicSetup', function() {
        return {
            modal: '',
            trigger: null,
            focusable(dialog) {
                return Array.from(dialog.querySelectorAll('input:not([type=hidden]), button:not([disabled])'));
            },
            open(event) {
                this.trigger = event.currentTarget;
                this.modal = this.trigger.dataset.modal;
                const dialog = this.$root.querySelector('[data-dialog="' + this.modal + '"]');
                // x-show reveals the dialog in a later task, and a hidden element can't take focus.
                if (dialog) setTimeout(() => this.focusable(dialog)[0].focus(), 50);
            },
            close() {
                if (this.modal === '') return;
                // Closing is Cancel: the next opening starts again from the saved values, without the
                // last refusal (the slot's fresh form token stays).
                const dialog = this.$root.querySelector('[data-dialog="' + this.modal + '"]');
                const form = dialog && dialog.querySelector('form');
                if (form) {
                    form.reset();
                    form.querySelectorAll('[data-form-error] > :not(input[type=hidden])').forEach((el) => el.remove());
                }
                this.modal = '';
                if (this.trigger) this.trigger.focus();
            },
            trap(event) {
                const items = this.focusable(event.currentTarget);
                const edge = event.shiftKey ? items[0] : items[items.length - 1];
                if (document.activeElement !== edge) return;
                event.preventDefault();
                (event.shiftKey ? items[items.length - 1] : items[0]).focus();
            },
        };
    });
}

if (typeof window.Alpine !== 'undefined') {
    registerAcademicSetup();
} else {
    document.addEventListener('alpine:init', registerAcademicSetup);
}
