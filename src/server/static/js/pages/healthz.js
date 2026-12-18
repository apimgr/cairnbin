function initHealthRefresh() {
    const refreshLink = document.querySelector('[data-js-health-refresh]');
    if (!refreshLink) return;

    const container = refreshLink.closest('.text-muted');
    if (!container) return;

    const line = document.createElement('p');
    line.className = 'auto-refresh';
    const countdown = document.createElement('span');
    countdown.id = 'countdown';
    const button = document.createElement('button');
    button.className = 'btn btn-secondary';
    button.type = 'button';

    const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    let paused = reducedMotion;
    let remaining = 30;
    let timer = null;

    function updateButton() {
        button.setAttribute('aria-pressed', String(paused));
        button.textContent = paused ? refreshLink.dataset.resumeLabel : refreshLink.dataset.pauseLabel;
    }

    function stopTimer() {
        if (timer !== null) window.clearInterval(timer);
        timer = null;
    }

    function startTimer() {
        stopTimer();
        timer = window.setInterval(() => {
            remaining -= 1;
            countdown.textContent = String(remaining);
            if (remaining <= 0) window.location.reload();
        }, 1000);
    }

    button.addEventListener('click', () => {
        paused = !paused;
        updateButton();
        if (paused) {
            stopTimer();
        } else {
            remaining = 30;
            countdown.textContent = String(remaining);
            startTimer();
        }
    });

    line.append(
        document.createTextNode(refreshLink.dataset.refreshPrefix || ''),
        countdown,
        document.createTextNode(refreshLink.dataset.refreshSuffix || ''),
        document.createTextNode(' '),
        button
    );
    container.appendChild(line);
    countdown.textContent = String(remaining);
    updateButton();
    if (!paused) startTimer();
}

document.addEventListener('DOMContentLoaded', initHealthRefresh, { once: true });
