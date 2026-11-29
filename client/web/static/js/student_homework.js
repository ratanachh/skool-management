// Homework form: a save that never reached the server keeps what the student typed on the page and
// says so. Nothing is stored on the device. Event names are those of htmx 4.
(function() {
    function showOffline(event, show) {
        const form = event.target.closest && event.target.closest('[data-testid="homework-form"]');
        const alert = form && form.querySelector('[data-homework-offline]');
        if (alert) alert.hidden = !show;
    }
    document.addEventListener('htmx:before:request', function(event) { showOffline(event, false); });
    document.addEventListener('htmx:error', function(event) {
        const ctx = event.detail && event.detail.ctx;
        if (ctx && !ctx.response) showOffline(event, true);
    });
})();
