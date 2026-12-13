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

// Asks before saving a stricter 2FA requirement, since it changes how people sign in next time. Runs as
// the form's onsubmit, ahead of htmx: stopping the event here means nothing is sent.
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

// ==========================================================================
// Exam setup (INC2-07): modals and the year -> term filter of the exam forms. Registered as an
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

// ==========================================================================
// Academic setup: one open dialog at a time. Focus starts on the first field (Cancel in a confirm),
// stays inside the dialog and returns to the button that opened it.
// ==========================================================================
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
