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

    // A picker change reloads the grid: with unsaved taps, ask first and put the picker back if the
    // teacher keeps them. Capture phase, so it runs before HTMX sees the change.
    document.addEventListener('change', function(event) {
        const pickers = event.target.closest && event.target.closest('[data-attendance-pickers]');
        if (!pickers) return;
        const grid = document.querySelector('[data-attendance-grid]');
        if (!grid || grid.dataset.dirty !== 'true') return;
        if (window.confirm(grid.dataset.discard || '')) return;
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
