// Teacher attendance grid: one tap cycles present -> absent -> late, "Mark all present"
// resets every row, the save bar counts live, and changing a picker with unsaved taps asks first.
// Event delegation, so it keeps working after HTMX swaps the grid. Nothing is stored on the device.
(function() {
    const CYCLE = ['PRESENT', 'ABSENT', 'LATE'];
    const BADGE = {
        PRESENT: 'bg-emerald-500/15 text-emerald-300',
        ABSENT: 'bg-red-500/15 text-red-300',
        LATE: 'bg-amber-500/15 text-amber-200',
    };
    const ALL_BADGES = Object.values(BADGE).join(' ').split(' ')
        .concat(['bg-blue-500/15', 'text-blue-200']);

    function label(grid, status) {
        return grid.dataset['label' + status.charAt(0) + status.slice(1).toLowerCase()] || status;
    }

    function setStatus(grid, button, status) {
        const row = button.closest('li');
        const input = row && row.querySelector('[data-attendance-status]');
        const badge = button.querySelector('[data-attendance-badge]');
        if (!input || !badge) return;
        input.value = status;
        button.dataset.status = status;
        badge.textContent = label(grid, status);
        badge.classList.remove.apply(badge.classList, ALL_BADGES);
        badge.classList.add.apply(badge.classList, BADGE[status].split(' '));
        const template = grid.dataset.labelToggle || '{name}: {status}';
        button.setAttribute('aria-label', template.replace('{name}', button.dataset.name || '').replace('{status}', label(grid, status)));
    }

    function updateCounts(grid) {
        const counts = { PRESENT: 0, ABSENT: 0, LATE: 0 };
        grid.querySelectorAll('[data-attendance-status]').forEach(function(input) {
            if (counts[input.value] !== undefined) counts[input.value]++;
        });
        const out = grid.querySelector('[data-attendance-counts]');
        if (out && out.dataset.template) {
            out.textContent = out.dataset.template
                .replace('{p}', counts.PRESENT).replace('{a}', counts.ABSENT).replace('{l}', counts.LATE);
        }
    }

    document.addEventListener('click', function(event) {
        const grid = event.target.closest && event.target.closest('[data-attendance-grid]');
        if (!grid) return;
        const toggle = event.target.closest('[data-attendance-toggle]');
        if (toggle) {
            const index = CYCLE.indexOf(toggle.dataset.status);
            // Excused or half day (set by an admin) goes to present on the first tap.
            setStatus(grid, toggle, CYCLE[(index + 1) % CYCLE.length]);
            grid.dataset.dirty = 'true';
            updateCounts(grid);
            return;
        }
        if (event.target.closest('[data-attendance-all-present]')) {
            grid.querySelectorAll('[data-attendance-toggle]').forEach(function(button) {
                setStatus(grid, button, 'PRESENT');
            });
            grid.dataset.dirty = 'true';
            updateCounts(grid);
        }
    });

    // Taps of a save the server refused, kept in memory only: { register, statuses }. A refused
    // date comes back without the grid, so they go back on the next grid of the same register (the
    // teacher fixes the date and saves again). Cleared by a saved page or another register.
    let pending = null;

    function collectTaps(grid) {
        const statuses = {};
        grid.querySelectorAll('[data-attendance-status]').forEach(function(input) {
            statuses[input.name.replace(/^status_/, '')] = input.value;
        });
        return statuses;
    }

    function applyTaps(grid, statuses) {
        let changed = false;
        grid.querySelectorAll('[data-attendance-toggle]').forEach(function(button) {
            const input = button.closest('li') && button.closest('li').querySelector('[data-attendance-status]');
            const status = input && statuses[input.name.replace(/^status_/, '')];
            if (status && BADGE[status] && status !== input.value) {
                setStatus(grid, button, status);
                changed = true;
            }
        });
        if (changed) grid.dataset.dirty = 'true';
        updateCounts(grid);
    }

    // htmx 4 event names (colon form); the old camelCase names never fire.
    document.addEventListener('htmx:before:request', function(event) {
        const grid = event.target && event.target.closest && event.target.closest('[data-attendance-grid]');
        if (grid && grid.dataset.dirty === 'true') {
            pending = { register: grid.dataset.attendanceRegister || '', statuses: collectTaps(grid) };
        }
    });

    document.addEventListener('htmx:after:swap', function() {
        const root = document.getElementById('attendance-root');
        if (!root) return;
        if (root.hasAttribute('data-attendance-saved')) {
            pending = null;
            return;
        }
        if (root.dataset.attendancePending) {
            try {
                pending = { register: root.dataset.attendanceRegister || '', statuses: JSON.parse(root.dataset.attendancePending) };
            } catch (e) {
                pending = null;
            }
        }
        const grid = root.querySelector('[data-attendance-grid]');
        if (!pending || !grid) return;
        if (grid.dataset.attendanceRegister !== pending.register) {
            pending = null;
            return;
        }
        applyTaps(grid, pending.statuses);
    });

    // A picker change reloads the grid: with unsaved taps, ask first and put the picker back if the
    // teacher keeps them. Capture phase, so it runs before HTMX sees the change.
    document.addEventListener('change', function(event) {
        const pickers = event.target.closest && event.target.closest('[data-attendance-pickers]');
        if (!pickers) return;
        const grid = document.querySelector('[data-attendance-grid]');
        if (!grid || grid.dataset.dirty !== 'true') return;
        if (window.confirm(grid.dataset.discard || '')) {
            pending = null;
            return;
        }
        event.stopImmediatePropagation();
        event.preventDefault();
        const field = event.target;
        if (field.tagName === 'SELECT') {
            Array.prototype.forEach.call(field.options, function(option) { option.selected = option.defaultSelected; });
        } else if (field.type === 'radio') {
            pickers.querySelectorAll('input[type=radio][name="' + field.name + '"]').forEach(function(radio) {
                radio.checked = radio.defaultChecked;
            });
        } else {
            field.value = field.defaultValue;
        }
    }, true);
})();
