// Cairnbin — Main JavaScript
// Progressive enhancement only. All core features work without this file.

// Recover once if a cache purge or stale worker prevents the page from rendering.
const bootRecoveryKey = 'cairnbin_recovered';
const bootRecoveryQueryKey = 'cairnbin_recovered';
const bootRecoveryTimer = window.setTimeout(async function () {
    const currentURL = new URL(window.location.href);
    let alreadyRecovered = currentURL.searchParams.get(bootRecoveryQueryKey) === '1';
    try {
        alreadyRecovered = alreadyRecovered || window.sessionStorage.getItem(bootRecoveryKey) === 'true';
    } catch (_) {
        // The query marker below handles browsers that block session storage.
    }

    if (alreadyRecovered) {
        showBootOfflineFallback();
        return;
    }

    let recoveryMarkerStored = false;
    try {
        window.sessionStorage.setItem(bootRecoveryKey, 'true');
        recoveryMarkerStored = window.sessionStorage.getItem(bootRecoveryKey) === 'true';
    } catch (_) {
        // A query marker below bounds recovery when session storage is blocked.
    }

    const cleanup = [];
    if ('serviceWorker' in navigator) {
        cleanup.push(navigator.serviceWorker.getRegistrations().then(registrations =>
            Promise.all(registrations.map(registration => registration.unregister()))
        ));
    }
    if ('caches' in window) {
        cleanup.push(caches.keys().then(keys => Promise.all(keys.map(key => caches.delete(key)))));
    }
    await Promise.race([
        Promise.allSettled(cleanup),
        new Promise(resolve => window.setTimeout(resolve, 2000))
    ]);
    if (recoveryMarkerStored) {
        window.location.reload();
    } else {
        currentURL.searchParams.set(bootRecoveryQueryKey, '1');
        window.location.replace(currentURL.href);
    }
}, 10000);

document.addEventListener('DOMContentLoaded', function () {
    window.clearTimeout(bootRecoveryTimer);
    try {
        window.sessionStorage.removeItem(bootRecoveryKey);
    } catch (_) {
        // The successful render remains usable when session storage is blocked.
    }
    const currentURL = new URL(window.location.href);
    if (currentURL.searchParams.has(bootRecoveryQueryKey)) {
        currentURL.searchParams.delete(bootRecoveryQueryKey);
        window.history.replaceState(window.history.state, '', currentURL.pathname + currentURL.search + currentURL.hash);
    }
}, { once: true });

const APP_BASE_PATH = (document.querySelector('meta[name="app-baseurl"]')?.content || '').replace(/\/$/, '');
const APP_BUILD = (() => {
    try {
        return new URL(document.currentScript.src, window.location.href).searchParams.get('v') || '';
    } catch (_) {
        return '';
    }
})();

const APP_API_BASE = APP_BASE_PATH + (document.querySelector('meta[name="api-base"]')?.content || '');
const BUILD_RELOAD_QUERY = 'cairnbin_build_reload';
const BUILD_RELOAD_STORAGE = 'cairnbin_build_reload';
const FETCH_TIMEOUT_MS = 30000;
let pendingBuildStamp = '';
let serverOnline = true;
let reconnectBanner = null;
let buildUpdateBanner = null;
let buildReloadScheduled = false;
let activeFetchCount = 0;
const pendingBuildResponses = new WeakSet();
const fetchTimeouts = new WeakMap();

function pageHasDirtyForm() {
    return Array.from(document.forms).some(form => form.dataset.dirty === 'true' || form.dataset.submitting === 'true');
}

document.addEventListener('input', event => {
    const form = event.target instanceof Element ? event.target.closest('form') : null;
    if (form) form.dataset.dirty = 'true';
}, true);

document.addEventListener('change', event => {
    const form = event.target instanceof Element ? event.target.closest('form') : null;
    if (form) form.dataset.dirty = 'true';
}, true);

function bannerSlot() {
    return document.getElementById('pwa-update-banner-slot') || document.getElementById('banner-dock');
}

function cloneTemplate(id) {
    const template = document.getElementById(id);
    return template && template.content.firstElementChild ? template.content.firstElementChild.cloneNode(true) : null;
}

function showReconnectBanner() {
    const slot = bannerSlot();
    if (!slot || reconnectBanner) return;
    reconnectBanner = cloneTemplate('pb-reconnect-banner-template');
    if (!reconnectBanner) return;
    const message = reconnectBanner.querySelector('[data-banner-message]');
    message.textContent = reconnectBanner.dataset.reconnecting;
    slot.appendChild(reconnectBanner);
}

function clearReconnectBanner() {
    if (reconnectBanner) reconnectBanner.remove();
    reconnectBanner = null;
}

function showBuildUpdateBanner() {
    const slot = bannerSlot();
    if (!slot || buildUpdateBanner) return;
    buildUpdateBanner = cloneTemplate('pb-build-update-banner-template');
    if (!buildUpdateBanner) return;
    const message = buildUpdateBanner.querySelector('[data-banner-message]');
    message.textContent = buildUpdateBanner.dataset.updateAvailable;
    const reload = buildUpdateBanner.querySelector('[data-banner-reload]');
    reload.textContent = buildUpdateBanner.dataset.updateNow;
    reload.addEventListener('click', () => reloadForNewBuild(true));
    slot.appendChild(buildUpdateBanner);
}

function clearBuildReloadMarker() {
    let storedTarget = '';
    try {
        const stored = window.sessionStorage.getItem(BUILD_RELOAD_STORAGE) || '';
        const separator = stored.lastIndexOf(':');
        if (separator >= 0) storedTarget = stored.slice(separator + 1);
    } catch (_) {
        // The URL marker below handles browsers that block session storage.
    }
    const url = new URL(window.location.href);
    const queryTarget = url.searchParams.get(BUILD_RELOAD_QUERY) || '';
    if ((storedTarget && storedTarget !== APP_BUILD) || (queryTarget && queryTarget !== APP_BUILD)) return;
    try {
        window.sessionStorage.removeItem(BUILD_RELOAD_STORAGE);
    } catch (_) {
        // The query marker below handles browsers that block session storage.
    }
    if (queryTarget) {
        url.searchParams.delete(BUILD_RELOAD_QUERY);
        window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
    }
}

function reloadForNewBuild(explicit) {
    if (!pendingBuildStamp || !serverOnline || buildReloadScheduled) return;
    if (!explicit && pageHasDirtyForm()) {
        showBuildUpdateBanner();
        return;
    }
    const url = new URL(window.location.href);
    if (!explicit && url.searchParams.has(BUILD_RELOAD_QUERY)) {
        showBuildUpdateBanner();
        return;
    }
    try {
        const attempted = window.sessionStorage.getItem(BUILD_RELOAD_STORAGE);
        if (!explicit && attempted === `${APP_BUILD}:${pendingBuildStamp}`) {
            showBuildUpdateBanner();
            return;
        }
        window.sessionStorage.setItem(BUILD_RELOAD_STORAGE, `${APP_BUILD}:${pendingBuildStamp}`);
    } catch (_) {
        if (!explicit) {
            url.searchParams.set(BUILD_RELOAD_QUERY, pendingBuildStamp);
            window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
        }
    }
    buildReloadScheduled = true;
    const registration = window.__swRegistration;
    if (registration && registration.waiting && navigator.serviceWorker) {
        serviceWorkerUpdateAccepted = true;
        try {
            registration.waiting.postMessage({ type: 'SKIP_WAITING' });
        } catch (_) {
            window.location.reload();
            return;
        }
        window.setTimeout(() => window.location.reload(), 5000);
        return;
    }
    window.location.reload();
}

function observeBuildStamp(stamp) {
    if (!stamp) return;
    if (APP_BUILD && stamp !== APP_BUILD) {
        pendingBuildStamp = stamp;
        const url = new URL(window.location.href);
        if (pageHasDirtyForm() || url.searchParams.has(BUILD_RELOAD_QUERY)) showBuildUpdateBanner();
        return;
    }
    if (APP_BUILD && stamp === APP_BUILD) {
        pendingBuildStamp = '';
        buildReloadScheduled = false;
        clearBuildReloadMarker();
    }
}

async function appFetch(input, options) {
    activeFetchCount++;
    const controller = new AbortController();
    const opts = Object.assign({}, options || {});
    const externalSignal = opts.signal;
    let propagateAbort;
    opts.signal = controller.signal;
    if (externalSignal) {
        if (externalSignal.aborted) controller.abort(externalSignal.reason);
        else {
            propagateAbort = () => controller.abort(externalSignal.reason);
            externalSignal.addEventListener('abort', propagateAbort, { once: true });
        }
    }
    const timeout = window.setTimeout(() => controller.abort(), FETCH_TIMEOUT_MS);
    let response;
    try {
        response = await fetch(input, opts);
        pendingBuildResponses.add(response);
        fetchTimeouts.set(response, timeout);
        observeBuildStamp(response.headers.get('X-Build'));
        if (response.status >= 500) {
            serverOnline = false;
            showReconnectBanner();
        } else if (response.ok) {
            serverOnline = true;
            clearReconnectBanner();
        }
        return response;
    } catch (error) {
        window.clearTimeout(timeout);
        activeFetchCount = Math.max(0, activeFetchCount - 1);
        serverOnline = false;
        showReconnectBanner();
        throw error;
    } finally {
        if (externalSignal && propagateAbort) externalSignal.removeEventListener('abort', propagateAbort);
    }
}

function finishBuildAwareAction(response) {
    if (response && pendingBuildResponses.delete(response)) {
        window.clearTimeout(fetchTimeouts.get(response));
        fetchTimeouts.delete(response);
        activeFetchCount = Math.max(0, activeFetchCount - 1);
    }
    if (activeFetchCount === 0 && pendingBuildStamp && serverOnline) reloadForNewBuild(false);
}

let buildPollTimer = 0;
let buildPollDelay = 1000;

function scheduleBuildPoll(delay, respectRetryAfter) {
    window.clearTimeout(buildPollTimer);
    const jitter = delay * (0.8 + Math.random() * 0.4);
    const jittered = respectRetryAfter ? Math.max(delay, Math.round(jitter)) : Math.max(1000, Math.round(jitter));
    buildPollTimer = window.setTimeout(checkServerBuild, jittered);
}

function retryAfterMilliseconds(value) {
    if (!value) return 0;
    const seconds = Number(value);
    if (Number.isFinite(seconds) && seconds > 0) return seconds * 1000;
    const date = Date.parse(value);
    return Number.isFinite(date) ? Math.max(0, date - Date.now()) : 0;
}

async function checkServerBuild() {
    if (!APP_API_BASE) {
        scheduleBuildPoll(15000);
        return;
    }
    if (document.visibilityState === 'hidden') {
        scheduleBuildPoll(15000);
        return;
    }
    let nextDelay = 15000;
    let respectRetryAfter = false;
    let response;
    try {
        response = await appFetch(`${APP_API_BASE}/server/version`, {
            headers: { Accept: 'application/json' },
        });
        if (!response.ok) {
            const retryAfter = retryAfterMilliseconds(response.headers.get('Retry-After'));
            respectRetryAfter = retryAfter > 0;
            nextDelay = retryAfter > 0
                ? retryAfter
                : Math.min(30000, Math.max(1000, buildPollDelay * 2));
            if (response.body) await response.body.cancel().catch(() => {});
            const error = new Error(`server status ${response.status}`);
            error.retryAfter = retryAfter;
            throw error;
        }
        await response.arrayBuffer();
        buildPollDelay = 1000;
        finishBuildAwareAction(response);
    } catch (error) {
        finishBuildAwareAction(response);
        const retryAfter = Number(error.retryAfter);
        respectRetryAfter = Number.isFinite(retryAfter) && retryAfter > 0;
        nextDelay = Number.isFinite(retryAfter) && retryAfter > 0
            ? retryAfter
            : Math.min(30000, Math.max(1000, buildPollDelay));
        buildPollDelay = Math.min(30000, buildPollDelay * 2);
    }
    scheduleBuildPoll(nextDelay, respectRetryAfter);
}

document.addEventListener('DOMContentLoaded', () => scheduleBuildPoll(1000), { once: true });
document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') scheduleBuildPoll(1000);
});
window.addEventListener('online', () => scheduleBuildPoll(1000));

function showBootOfflineFallback() {
    const main = cloneTemplate('pb-offline-main-template');
    if (!main) return;
    document.title = main.dataset.offlineTitle;
    document.documentElement.lang = document.documentElement.lang || 'en';
    const heading = main.querySelector('[data-offline-heading]');
    const message = main.querySelector('[data-offline-message]');
    const reload = main.querySelector('[data-offline-reload]');
    heading.textContent = main.dataset.offlineHeadingText;
    message.textContent = main.dataset.offlineBody;
    reload.href = window.location.href;
    reload.textContent = main.dataset.offlineRetry;
    document.body.replaceChildren(main);
}

function storeOfflineCopy() {
    if (!('caches' in window)) return;
    const copy = {
        lang: document.documentElement.lang || 'en',
        dir: document.documentElement.dir || 'ltr',
        title: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineTitle || '',
        heading: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineHeadingText || '',
        message: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineBody || '',
        unavailable_title: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineUnavailableTitle || '',
        unavailable_heading: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineUnavailableHeading || '',
        unavailable_message: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineUnavailableBody || '',
        reload: document.querySelector('#pb-offline-main-template')?.content.firstElementChild.dataset.offlineRetry || ''
    };
    caches.open('cairnbin-offline-strings').then(cache => cache.put(
        '/offline-strings.json',
        new Response(JSON.stringify(copy), { headers: { 'Content-Type': 'application/json' } })
    )).catch(() => {});
}

storeOfflineCopy();

// ─── Toast Notifications ─────────────────────────────────────────────────────

// getToastContainer returns the server-rendered shared notification container.
function getToastContainer() {
    return document.querySelector('[data-js-toast-container]');
}

// Auto-dismiss durations are rendered from notify.webui.
function configuredToastDuration(attribute, fallback) {
    var container = document.querySelector('[data-js-toast-container]');
    if (!container || container.dataset[attribute] === undefined) return fallback;
    var seconds = Number(container.dataset[attribute]);
    return Number.isFinite(seconds) && seconds >= 0 ? seconds * 1000 : fallback;
}

const TOAST_DURATIONS = {
    success: configuredToastDuration('duration', 3000),
    info: configuredToastDuration('duration', 3000),
    warning: configuredToastDuration('warningDuration', 5000),
    error: 0
};
const TOAST_ICONS = { success: '✓', error: '✗', warning: '⚠', info: 'ℹ' };
const TOAST_MAX_VISIBLE = 5;

// toastQueue holds toasts created while TOAST_MAX_VISIBLE are already shown;
// they render as space frees up (PART 16: "Older toasts queue until space
// available").
var toastQueue = [];
var formFieldErrorID = 0;

// visibleToastCount counts transient toasts currently shown (persistent
// entries like the SW update banner and offline indicator are excluded —
// they are not marked data-toast).
function visibleToastCount() {
    return getToastContainer().querySelectorAll('.toast[data-toast="true"]:not(.toast-removing)').length;
}

// processToastQueue renders the next queued toast once a slot frees up.
function processToastQueue() {
    if (toastQueue.length === 0 || visibleToastCount() >= TOAST_MAX_VISIBLE) return;
    const container = getToastContainer();
    if (!container) return;
    const toast = toastQueue.shift();
    container.prepend(toast);
    if (toast.__toastDuration > 0) armToastTimer(toast, toast.__toastDuration);
}

// armToastTimer starts (or resumes) the auto-dismiss countdown for a toast.
function armToastTimer(toast, duration) {
    toast.__toastRemaining = duration;
    toast.__toastStart = Date.now();
    toast.__toastTimer = setTimeout(function () { dismissToast(toast); }, duration);
    updateToastProgress(toast);
}

// updateToastProgress keeps the native progress element synchronized with the
// same timer used for auto-dismiss, including the remaining time after hover.
function updateToastProgress(toast) {
    if (!toast.__toastProgress || !toast.__toastTimer) return;
    var remaining = Math.max(0, toast.__toastRemaining - (Date.now() - toast.__toastStart));
    toast.__toastProgress.value = remaining;
    toast.__toastProgressFrame = requestAnimationFrame(function () { updateToastProgress(toast); });
}

// pauseToastTimer stops the countdown and progress update loop on hover.
function pauseToastTimer(toast) {
    if (!toast.__toastTimer) return;
    clearTimeout(toast.__toastTimer);
    toast.__toastTimer = null;
    toast.__toastRemaining -= Date.now() - toast.__toastStart;
    if (toast.__toastProgressFrame) cancelAnimationFrame(toast.__toastProgressFrame);
    if (toast.__toastProgress) toast.__toastProgress.value = Math.max(0, toast.__toastRemaining);
}

// resumeToastTimer restarts the countdown with the time remaining when hover ends.
function resumeToastTimer(toast) {
    if (toast.__toastTimer || toast.__toastRemaining == null) return;
    toast.__toastStart = Date.now();
    toast.__toastTimer = setTimeout(function () { dismissToast(toast); }, Math.max(toast.__toastRemaining, 0));
    updateToastProgress(toast);
}

// dismissToast plays the fade-out animation, removes the toast, then
// promotes the next queued toast (if any) into its place.
function dismissToast(toast) {
    if (toast.__toastTimer) clearTimeout(toast.__toastTimer);
    if (toast.__toastProgressFrame) cancelAnimationFrame(toast.__toastProgressFrame);
    if (toast.classList.contains('toast-removing')) return;
    toast.classList.add('toast-removing');
    toast.addEventListener('animationend', function onEnd() {
        toast.removeEventListener('animationend', onEnd);
        if (toast.parentNode) toast.parentNode.removeChild(toast);
        processToastQueue();
    });
}

// showToast displays a transient notification in the #toast-container element.
// type: 'info' | 'success' | 'warning' | 'error'
function showToast(message, type, requestedDuration) {
    const container = getToastContainer();
    if (!container) return;
    var toastType = type || 'info';
    var template = document.getElementById('pb-toast-template');
    if (!template || !template.content.firstElementChild) return;
    var toast = template.content.firstElementChild.cloneNode(true);
    toast.classList.add('toast-' + toastType);
    toast.setAttribute('role', 'alert');
    toast.setAttribute('aria-live', 'polite');
    toast.dataset.toast = 'true';

    var icon = toast.querySelector('.toast-icon');
    icon.textContent = TOAST_ICONS[toastType] || TOAST_ICONS.info;

    var msg = toast.querySelector('.toast-message');
    msg.textContent = message;

    var close = toast.querySelector('.toast-close');
    close.addEventListener('click', function (event) {
        event.stopPropagation();
        dismissToast(toast);
    });

    toast.addEventListener('click', function () { dismissToast(toast); });

    var duration = requestedDuration === undefined ? TOAST_DURATIONS[toastType] : Number(requestedDuration);
    if (duration === undefined || !Number.isFinite(duration) || duration < 0) duration = TOAST_DURATIONS.info;
    toast.__toastDuration = duration;
    var progress = toast.querySelector('.toast-progress');
    progress.hidden = duration <= 0;
    if (duration > 0) {
        progress.max = duration;
        progress.value = duration;
        toast.__toastProgress = progress;
        toast.addEventListener('mouseenter', function () { pauseToastTimer(toast); });
        toast.addEventListener('mouseleave', function () { resumeToastTimer(toast); });
    }

    if (visibleToastCount() >= TOAST_MAX_VISIBLE) {
        toastQueue.push(toast);
        return;
    }
    container.prepend(toast);
    if (duration > 0) armToastTimer(toast, duration);
}

document.querySelectorAll('.flash[data-toast-message]').forEach(function (flash) {
    showToast(flash.dataset.toastMessage, flash.dataset.toastKind);
    flash.remove();
});

// Escape dismisses the topmost (newest, first-rendered) toast.
document.addEventListener('keydown', function (event) {
    if (event.key !== 'Escape') return;
    var topmost = document.querySelector('[data-js-toast-container] .toast[data-toast="true"]:not(.toast-removing)');
    if (topmost) dismissToast(topmost);
});

// ─── Service worker ───────────────────────────────────────────────────────────

let serviceWorkerUpdateAccepted = false;
let serviceWorkerReloading = false;

function isInstalledApp() {
    return window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
}

async function removeServiceWorkers() {
    try {
        const scope = `${window.location.origin}${APP_BASE_PATH}/`;
        const registrations = await navigator.serviceWorker.getRegistrations();
        await Promise.all(registrations.filter(registration => registration.scope === scope).map(registration => registration.unregister()));
        const names = await caches.keys();
        await Promise.all(names.filter(name => name.startsWith('cairnbin-')).map(name => caches.delete(name)));
    } catch (_) {
        // Storage may be unavailable; the page remains usable without a worker.
    }
}

// reloadForServiceWorkerUpdate reloads at most once after an accepted update.
function reloadForServiceWorkerUpdate() {
    if (serviceWorkerReloading) return;
    serviceWorkerReloading = true;
    window.location.reload();
}

if ('serviceWorker' in navigator) {
    // Register once at page load. Updates observed before acceptance are ignored.
    navigator.serviceWorker.addEventListener('controllerchange', () => {
        if (serviceWorkerUpdateAccepted) reloadForServiceWorkerUpdate();
    });

    window.addEventListener('load', async () => {
        const workerRequired = document.querySelector('meta[name="service-worker"][content="required"]') !== null;
        if (!isInstalledApp() && !workerRequired) {
            await removeServiceWorkers();
            return;
        }

        try {
            const registration = await navigator.serviceWorker.register(`${APP_BASE_PATH}/sw.js`, {
                scope: `${APP_BASE_PATH}/`,
                updateViaCache: 'none'
            });

            const checkForUpdate = () => registration.update().catch(() => {});
            document.addEventListener('visibilitychange', () => {
                if (document.visibilityState === 'visible') checkForUpdate();
            });
            window.addEventListener('online', checkForUpdate);

            if (navigator.onLine) {
                const variant = document.querySelector('meta[name="offline-variant"]')?.content || '';
                if (variant) {
                    navigator.serviceWorker.ready.then(readyRegistration => {
                        const worker = navigator.serviceWorker.controller || readyRegistration.active;
                        if (worker) worker.postMessage({ type: 'OFFLINE_VARIANT', variant });
                    });
                }
            }

            // Detect when a new service worker version is waiting.
            registration.addEventListener('updatefound', () => {
                const newWorker = registration.installing;
                if (!newWorker) return;
                newWorker.addEventListener('statechange', () => {
                    if (newWorker.state === 'installed' && navigator.serviceWorker.controller) {
                        showUpdateBanner(registration);
                    }
                });
            });

            // Registration can resolve after updatefound has already fired.
            // Check the settled state too so an existing profile cannot miss
            // the prompt for a worker that is already waiting.
            if (registration.waiting && navigator.serviceWorker.controller) {
                serviceWorkerUpdateAccepted = true;
                window.setTimeout(reloadForServiceWorkerUpdate, 5000);
                registration.waiting.postMessage({ type: 'SKIP_WAITING' });
            }

            checkForUpdate();

            // Recheck while an installed app or browser tab remains open.
            setInterval(checkForUpdate, 60 * 60 * 1000);
        } catch (_) {
            // Service worker unavailable — not an error condition.
        }
    });

}

// showUpdateBanner places the update prompt after server-rendered announcements.
function showUpdateBanner(registration) {
    const installed = isInstalledApp();
    if (!installed) {
        if (registration.waiting) {
            serviceWorkerUpdateAccepted = true;
            registration.waiting.postMessage({ type: 'SKIP_WAITING' });
        }
        return;
    }
    if (buildUpdateBanner) return;
    if (document.getElementById('sw-update-banner')) return;
    const banner = cloneTemplate('pb-sw-update-banner-template');
    if (!banner) return;
    const dock = document.getElementById('banner-dock');
    const labels = dock ? dock.dataset : {};
    banner.querySelector('[data-banner-message]').textContent = banner.dataset.updateAvailable;
    const applyBtn = banner.querySelector('[data-banner-update]');
    applyBtn.textContent = labels.updateNow;
    applyBtn.addEventListener('click', applyUpdate);
    const dismissBtn = banner.querySelector('[data-banner-later]');
    dismissBtn.textContent = labels.updateLater;
    dismissBtn.setAttribute('aria-label', labels.updateLater);
    dismissBtn.addEventListener('click', () => banner.remove());
    const slot = document.getElementById('pwa-update-banner-slot');
    if (!slot) return;
    slot.appendChild(banner);
    window.__swRegistration = registration;
}

// applyUpdate signals a waiting worker and always reloads, even if it vanished
// or never takes control after the user accepts the update.
function applyUpdate() {
    serviceWorkerUpdateAccepted = true;
    const reg = window.__swRegistration;
    if (reg && reg.waiting) {
        window.setTimeout(reloadForServiceWorkerUpdate, 5000);
        try {
            reg.waiting.postMessage({ type: 'SKIP_WAITING' });
        } catch (_) {
            reloadForServiceWorkerUpdate();
        }
    } else {
        reloadForServiceWorkerUpdate();
    }
}

// ─── Help page install prompt ───────────────────────────────────────────────

let deferredInstallPrompt = null;
let installAction = null;

document.addEventListener('DOMContentLoaded', function () {
    installAction = document.querySelector('[data-js-install-section] [data-install-action]');
    if (!installAction) return;
    installAction.addEventListener('click', function () {
        if (!deferredInstallPrompt) return;
        deferredInstallPrompt.prompt();
        deferredInstallPrompt.userChoice.then(function () {
            deferredInstallPrompt = null;
            installAction.hidden = true;
        });
    });
});

// Language selector (PART 30): the footer form is a plain GET form that works
// without JavaScript. As progressive enhancement, changing the select submits
// it immediately and the Go button is hidden.
document.addEventListener('DOMContentLoaded', function () {
    document.querySelectorAll('form.lang-selector').forEach(function (form) {
        const select = form.querySelector('select[name="lang"]');
        const go = form.querySelector('.lang-selector-go');
        if (!select) return;
        if (go) go.hidden = true;
        select.addEventListener('change', function () {
            form.requestSubmit();
        });
    });
});

// Preferences language selection submits the existing POST form immediately.
// The submit button remains available when JavaScript is disabled.
document.addEventListener('DOMContentLoaded', function () {
    const select = document.getElementById('pref-language');
    if (!select || !select.form) return;
    select.addEventListener('change', function () {
        select.form.requestSubmit();
    });
});

// Destructive-action confirmation (PART 16: native <dialog>, never confirm()).
// A form carrying data-confirm="message" is intercepted on submit, the shared
// #confirm-dialog is shown with that message, and the form is re-submitted only
// when the user picks Confirm. Without JavaScript the form submits directly;
// the server enforces authorization either way.
let confirmFormSequence = 0;
document.addEventListener('submit', function (event) {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || !form.hasAttribute('data-confirm')) return;
    if (form.dataset.confirmed === 'true') {
        delete form.dataset.confirmed;
        return;
    }
    const dlg = document.getElementById('confirm-dialog');
    const confirmButton = document.getElementById('confirm-dialog-confirm');
    if (!dlg || !confirmButton || typeof dlg.showModal !== 'function') return;
    // Stop the event before the form's own listeners (submit-loading) see it,
    // so cancelling the dialog leaves the submit button untouched.
    event.preventDefault();
    event.stopImmediatePropagation();
    const message = document.getElementById('confirm-dialog-message');
    if (message) message.textContent = form.getAttribute('data-confirm');
    if (!form.id) form.id = `confirm-form-${++confirmFormSequence}`;
    confirmButton.setAttribute('form', form.id);
    function confirmAndClose(event) {
        event.preventDefault();
        dlg.close('confirm');
    }
    confirmButton.addEventListener('click', confirmAndClose, {once: true});
    dlg.returnValue = '';
    dlg.addEventListener('close', function onClose() {
        dlg.removeEventListener('close', onClose);
        confirmButton.removeEventListener('click', confirmAndClose);
        if (dlg.returnValue === 'confirm') {
            form.dataset.confirmed = 'true';
            form.requestSubmit(confirmButton);
        }
    });
    dlg.showModal();
}, true);

// Backdrop click closes any open native <dialog> (PART 16 Modals). A click on
// the dialog's own padding reports the dialog as target, so the pointer
// coordinates are compared with the dialog box to tell backdrop from content.
document.addEventListener('click', function (event) {
    const dlg = event.target;
    if (!(dlg instanceof HTMLDialogElement) || !dlg.open) return;
    const box = dlg.getBoundingClientRect();
    const outside = event.clientX < box.left || event.clientX > box.right
        || event.clientY < box.top || event.clientY > box.bottom;
    if (outside && typeof dlg.__requestClose === 'function') {
        dlg.__requestClose();
    } else if (outside) {
        dlg.close();
    }
});

// Capture the install prompt; never show the browser default automatically.
window.addEventListener('beforeinstallprompt', function (event) {
    if (!document.querySelector('[data-js-install-section] [data-install-action]')) return;
    event.preventDefault();
    deferredInstallPrompt = event;
    const button = document.querySelector('[data-js-install-section] [data-install-action]');
    button.hidden = false;
});

// Hide the affordance once the app is installed.
window.addEventListener('appinstalled', function () {
    deferredInstallPrompt = null;
    if (installAction) installAction.hidden = true;
});

// ─── Offline Detection ───────────────────────────────────────────────────────

// Toggle a persistent offline-indicator entry inside the notification container based on
// network connectivity, so it shares the single fixed-position notification slot
// rather than pinning its own element to the viewport.
function updateOfflineIndicator() {
    const existing = document.querySelector('[data-js-offline-indicator]');
    if (navigator.onLine) {
        if (existing) existing.remove();
        return;
    }
    if (existing) return;
    const indicator = cloneTemplate('pb-offline-indicator-template');
    const container = getToastContainer();
    if (!indicator || !container) return;
    indicator.textContent = indicator.dataset.offlineLabel;
    container.appendChild(indicator);
}

window.addEventListener('online', updateOfflineIndicator);
window.addEventListener('offline', updateOfflineIndicator);

document.addEventListener('DOMContentLoaded', updateOfflineIndicator);

// ─── Theme ────────────────────────────────────────────────────────────────────

// Source of truth is the server-readable `theme` cookie rendered as the class on
// <html> (PART 16). No preference is read from localStorage. The header <form>
// POSTs to /server/preferences and the server sets the cookie on every click.

// THEME_CYCLE is the cycle order, matching nextTheme() on the server.
const THEME_CYCLE = ['dark', 'light', 'auto'];

// currentTheme reads the LIVE active mode from the class on <html> (theme-dark by default).
function currentTheme() {
    const cls = document.documentElement.className || '';
    const m = cls.match(/theme-(dark|light|auto)/);
    return m ? m[1] : 'dark';
}

document.addEventListener('DOMContentLoaded', () => {
    document.querySelectorAll('.theme-toggle-form').forEach((form) => {
        form.addEventListener('submit', async (event) => {
            event.preventDefault();
            const next = THEME_CYCLE[(THEME_CYCLE.indexOf(currentTheme()) + 1) % THEME_CYCLE.length];
            form.elements.theme.value = next;
            let response;
            try {
                response = await appFetch(form.action, {
                    method: 'POST',
                    body: new FormData(form),
                    credentials: 'same-origin',
                    redirect: 'manual'
                });
                if (response.status !== 303 && response.type !== 'opaqueredirect') {
                    throw new Error(String(response.status));
                }
                document.documentElement.classList.remove(...THEME_CYCLE.map((theme) => `theme-${theme}`));
                document.documentElement.classList.add(`theme-${next}`);
                form.elements.theme.value = THEME_CYCLE[(THEME_CYCLE.indexOf(next) + 1) % THEME_CYCLE.length];
            } catch (_) {
                finishBuildAwareAction(response);
                setSubmitBusy(form, false);
                form.submit();
                return;
            }
            finishBuildAwareAction(response);
            setSubmitBusy(form, false);
        });
    });
});

// ─── Copy controls ───────────────────────────────────────────────────────────

document.addEventListener('DOMContentLoaded', () => {
    const copyButtons = document.querySelectorAll('[data-js-copy]');
    if (!navigator.clipboard) {
        copyButtons.forEach(btn => { btn.hidden = true; });
        return;
    }
    copyButtons.forEach(btn => {
        btn.addEventListener('click', () => {
            const target = btn.dataset.copyTarget ? document.getElementById(btn.dataset.copyTarget) : null;
            const text = btn.dataset.copy || (target && target.textContent.trim()) || (btn.previousElementSibling && btn.previousElementSibling.textContent.trim());
            if (!text) return;

            navigator.clipboard.writeText(text).then(() => {
                // Icon-only buttons (footer/preferences/help) mark their icon span
                // aria-hidden; labeled buttons carry plain visible text in .copy-text.
                // Both cases save their original content and restore it on revert,
                // instead of assuming a fixed pre-copy label.
                const icon = btn.querySelector('.copy-icon');
                const iconOnly = btn.querySelector('.copy-text[aria-hidden]');
                const label = btn.querySelector('.copy-text:not([aria-hidden])');
                const restore = [];
                const copiedLabel = btn.getAttribute('data-copied-label') || (label ? label.textContent : '');

                if (icon) {
                    restore.push([icon, icon.textContent]);
                    icon.textContent = '✓';
                }
                if (iconOnly) {
                    restore.push([iconOnly, iconOnly.textContent]);
                    iconOnly.textContent = '✓';
                }
                if (label) {
                    restore.push([label, label.textContent]);
                    label.textContent = copiedLabel;
                }
                if (!icon && !iconOnly && !label) {
                    restore.push([btn, btn.textContent]);
                    btn.textContent = '✓ ' + copiedLabel;
                }

                btn.classList.add('is-copied');

                setTimeout(() => {
                    restore.forEach(([el, val]) => { el.textContent = val; });
                    btn.classList.remove('is-copied');
                }, 2000);
            }).catch(() => {
                // Fallback: select the adjacent code element
                const block = btn.closest('.code-block');
                const code = block && block.querySelector('.code-content');
                if (code) {
                    const range = document.createRange();
                    range.selectNodeContents(code);
                    const sel = window.getSelection();
                    sel.removeAllRanges();
                    sel.addRange(range);
                }
            });
        });
    });
});

// ─── Site Banner dismissal (AI.md 22589-22605) ───────────────────────────────

// The server persists announcement dismissal; this only avoids the redirect.
document.addEventListener('DOMContentLoaded', () => {
    document.querySelectorAll('.site-banner .site-banner-dismiss').forEach((form) => {
        form.addEventListener('submit', (e) => {
            if (!window.fetch || !window.FormData) return;
            e.preventDefault();
            window.fetch(form.action, {
                method: 'POST',
                body: new FormData(form),
                credentials: 'same-origin',
                headers: {'Accept': 'text/html'}
            }).then((response) => {
                if (!response.ok) {
                    form.submit();
                    return;
                }
                const banner = form.closest('.site-banner');
                if (banner) banner.remove();
            }).catch(() => form.submit());
        });
    });
});

// ─── Submit button loading state ─────────────────────────────────────────────

const submitLabel = btn => btn instanceof HTMLInputElement ? btn.value : btn.textContent;
const setSubmitLabel = (btn, label) => {
    if (btn instanceof HTMLInputElement) btn.value = label;
    else btn.textContent = label;
};

function setSubmitBusy(form, busy) {
    Array.from(form.elements).filter(el => el.type === 'submit').forEach(btn => {
        if (busy) {
            btn.dataset.idleText ??= submitLabel(btn) || '';
            btn.style.setProperty('--btn-hold-width', `${btn.offsetWidth}px`);
            btn.setAttribute('aria-busy', 'true');
            btn.setAttribute('aria-disabled', 'true');
            const loadingText = btn.dataset.loadingText || '';
            if (loadingText) {
                setSubmitLabel(btn, loadingText);
            }
        } else {
            btn.removeAttribute('aria-busy');
            btn.removeAttribute('aria-disabled');
            if (btn.dataset.idleText !== undefined) setSubmitLabel(btn, btn.dataset.idleText);
            btn.style.removeProperty('--btn-hold-width');
        }
    });
    if (busy) form.dataset.submitting = 'true';
    else delete form.dataset.submitting;
}

document.addEventListener('submit', event => {
    const form = event.target;
    if (!(form instanceof HTMLFormElement) || form.method === 'dialog') return;
    if (form.dataset.submitAfterNormalize) {
        delete form.dataset.submitAfterNormalize;
        return;
    }
    if (form.dataset.submitting) {
        event.preventDefault();
        return;
    }
    setSubmitBusy(form, true);
}, true);

window.addEventListener('pageshow', event => {
    if (event.persisted) {
        document.querySelectorAll('form[data-submitting]').forEach(form => setSubmitBusy(form, false));
    }
});

// ─── API helper ───────────────────────────────────────────────────────────────

async function fetchAPI(endpoint, options) {
    const opts = options || {};
    const defaults = {
        headers: {
            'Content-Type': 'application/json',
            'Accept': 'application/json',
        },
    };
    const response = await appFetch(endpoint, Object.assign({}, defaults, opts));
    if (!response.ok) {
        const err = await response.json().catch(() => ({}));
        finishBuildAwareAction(response);
        throw new Error(err.detail || err.error || response.statusText);
    }
    const data = await response.json().finally(() => finishBuildAwareAction(response));
    return data;
}

// ─── Consent form enhancement ────────────────────────────────────────────────

(function () {
    'use strict';

    function enhancePost(form) {
        form.addEventListener('submit', function (event) {
            if (!window.fetch || !window.FormData) return;
            event.preventDefault();
            window.fetch(form.action, {
                method: 'POST',
                body: new FormData(form),
                credentials: 'same-origin',
                headers: {'Accept': 'text/html'}
            }).then(function (response) {
                if (!response.ok) {
                    form.submit();
                    return;
                }
                window.location.reload();
            }).catch(function () {
                form.submit();
            });
        });
    }

    document.querySelectorAll('form[action$="/server/consent"]').forEach(enhancePost);

    var preferencesTrigger = null;
    function requestClosePreferences() {
        var dialog = document.getElementById('cookie-preferences-modal');
        if (dialog && dialog.open) dialog.close();
        if (preferencesTrigger && preferencesTrigger.isConnected) preferencesTrigger.focus();
    }

    document.querySelectorAll('[data-js-cookie-preferences]').forEach(function (trigger) {
        trigger.addEventListener('click', function (event) {
            var dialog = document.getElementById('cookie-preferences-modal');
            if (!dialog || typeof dialog.showModal !== 'function') return;
            event.preventDefault();
            preferencesTrigger = trigger;
            dialog.__requestClose = requestClosePreferences;
            dialog.showModal();
        });
    });
})();

// ─── Create page enhancements (merged from create.js) ─────────────────────────

// Cairnbin — Create page enhancements
// Progressive enhancement only — the form works as a plain POST without any
// of this. These handlers add convenience for JS-capable browsers.
(function () {
    // Reveal copy controls only when the browser supports the clipboard API.
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        document.querySelectorAll('[data-js-copy][data-copy-target]').forEach(function (btn) {
            if (btn.dataset.copyTarget === 'created-owner-token-value' ||
                btn.dataset.copyTarget.startsWith('revealed-owner-token-')) {
                btn.hidden = false;
            }
        });
    }

    // Tab key inserts spaces in the textarea instead of moving focus.
    const content = document.getElementById('content');
    if (content) {
        content.addEventListener('keydown', function (e) {
            if (e.key === 'Tab') {
                e.preventDefault();
                const start = this.selectionStart;
                const end = this.selectionEnd;
                this.value = this.value.substring(0, start) + '    ' + this.value.substring(end);
                this.selectionStart = this.selectionEnd = start + 4;
            }
        });
        content.focus();
    }

})();

// ─── Create form: link-mode content hint (progressive enhancement) ────────────

// There is no is_link checkbox — the server auto-detects a link paste from
// content shape alone (entire trimmed content is exactly one http:// or
// https:// URL, nothing else). This listener only mirrors that same rule
// client-side to swap the content label and hide the (meaningless) language
// field as a visual hint; it changes nothing about validation or submission,
// which the server always re-checks authoritatively.
document.addEventListener('DOMContentLoaded', () => {
    const content = document.getElementById('content');
    const contentLabel = document.getElementById('content-label');
    const languageGroup = document.getElementById('language-group');
    if (!content || !contentLabel) return;

    const textLabel = contentLabel.textContent;
    const linkLabel = contentLabel.dataset.linkLabel || textLabel;
    const singleURLPattern = /^https?:\/\/\S+$/;

    const updateLinkHint = () => {
        const trimmed = content.value.trim();
        const isLink = singleURLPattern.test(trimmed);
        contentLabel.textContent = isLink ? linkLabel : textLabel;
        if (languageGroup) {
            languageGroup.hidden = isLink;
        }
    };

    content.addEventListener('input', updateLinkHint);
    updateLinkHint();
});

// ─── Remove page enhancements (merged from remove.js) ─────────────────────────

// API documentation viewers load only from their route-scoped scripts.

// ─── Form validation (AI.md PART 16, Form Validation) ──────────────────────
// Progressive enhancement over native HTML5 validation (required/pattern/
// type=). Every field's own required/pattern/type attributes remain the
// single source of truth for validity — this only adds inline, accessible
// error messaging: validate on blur (not while typing), clear the error the
// moment the field becomes valid again, mirror the native "invalid" event
// fired on submit, and focus the first invalid field on submit.
function initFormValidation() {
    function showFieldError(el, error) {
        el.setAttribute('aria-invalid', 'true');
        error.textContent = el.validationMessage;
        error.hidden = false;
        const group = el.closest('.form-group');
        if (group) group.classList.add('error');
    }

    function clearFieldError(el, error) {
        el.setAttribute('aria-invalid', 'false');
        error.textContent = '';
        error.hidden = true;
        const group = el.closest('.form-group');
        if (group) group.classList.remove('error');
    }

    var fields = document.querySelectorAll('form input:not([type="hidden"]):not([type="submit"]):not([type="button"]):not([type="reset"]), form select, form textarea');
    fields.forEach(function (el) {
        if (!el.id) {
            formFieldErrorID += 1;
            el.id = 'form-field-' + formFieldErrorID;
        }
        var error = document.getElementById(el.id + '-error');
        if (!error) {
            error = cloneTemplate('pb-field-error-template');
            if (!error) return;
            error.id = el.id + '-error';
            el.insertAdjacentElement('afterend', error);
        }
        var describedBy = (el.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
        if (!describedBy.includes(error.id)) describedBy.push(error.id);
        el.setAttribute('aria-describedby', describedBy.join(' '));
        if (!el.hasAttribute('aria-invalid')) el.setAttribute('aria-invalid', 'false');

        function normalizeAndCheck() {
            if (el instanceof HTMLInputElement && el.type === 'password') {
                const hasEdgeWhitespace = el.value !== el.value.trim();
                el.setCustomValidity(hasEdgeWhitespace ? el.dataset.passwordWhitespace : '');
            } else if (el instanceof HTMLTextAreaElement || (el instanceof HTMLInputElement && ['text', 'email', 'url', 'search', 'tel'].includes(el.type))) {
                el.value = el.value.trim();
            }
            return el.checkValidity();
        }

        // Validate on blur — never while the user is still typing.
        el.addEventListener('blur', function () {
            if (normalizeAndCheck()) {
                clearFieldError(el, error);
            } else {
                showFieldError(el, error);
            }
        });

        // Clear on fix — only re-check once an error has already been shown;
        // don't validate a field's first pass while the user is typing.
        el.addEventListener('input', function () {
            if (el instanceof HTMLInputElement && el.type === 'password') {
                el.setCustomValidity(el.value !== el.value.trim() ? el.dataset.passwordWhitespace : '');
            }
            if (el.getAttribute('aria-invalid') === 'true' && el.checkValidity()) {
                clearFieldError(el, error);
            }
        });

        // Native "invalid" event fires on submit attempt.
        el.addEventListener('invalid', function () {
            if (el instanceof HTMLInputElement && el.type === 'password' && el.value !== el.value.trim()) {
                el.setCustomValidity(el.dataset.passwordWhitespace);
            }
            showFieldError(el, error);
        });
    });

    document.querySelectorAll('form').forEach(function (form) {
        form.addEventListener('submit', function (event) {
            var changed = false;
            form.querySelectorAll('input:not([type="hidden"]):not([type="submit"]):not([type="button"]):not([type="reset"]), textarea').forEach(function (el) {
                if (el instanceof HTMLInputElement && el.type === 'password') {
                    el.setCustomValidity(el.value !== el.value.trim() ? el.dataset.passwordWhitespace : '');
                } else if (el instanceof HTMLTextAreaElement || (el instanceof HTMLInputElement && ['text', 'email', 'url', 'search', 'tel'].includes(el.type))) {
                    var trimmed = el.value.trim();
                    if (trimmed !== el.value) {
                        el.value = trimmed;
                        changed = true;
                    }
                }
            });
            if (changed) {
                event.preventDefault();
                form.dataset.submitAfterNormalize = 'true';
                form.requestSubmit(event.submitter || undefined);
            }
        });
    });

    // Focus the first invalid field on submit (native validation already
    // blocks submission — this just improves where focus lands).
    document.querySelectorAll('form').forEach(function (form) {
        form.addEventListener('submit', function () {
            if (!form.checkValidity()) {
                var firstInvalid = form.querySelector(':invalid');
                if (firstInvalid) {
                    firstInvalid.focus();
                }
            }
        });
    });
}

document.addEventListener('DOMContentLoaded', initFormValidation);

// ─── Smart menu (PART 16) ─────────────────────────────────────────────────────

// Inline links when they all fit next to the brand and header actions, the
// hamburger otherwise; re-evaluated on load, font load, and resize. Without JS
// the width-based CSS defaults apply.
(function () {
    const header = document.querySelector('[data-js-nav-header]');
    if (!header) return;
    const root = document.documentElement;
    const desktop = window.matchMedia('(min-width: 768px)');
    const links = header.querySelector('[data-js-nav-links]');
    const brand = header.querySelector('[data-js-nav-brand]');
    const actions = header.querySelector('[data-js-nav-actions]');
    if (!links || !brand || !actions) return;

    function update() {
        links.removeAttribute('data-js-nav-measure');
        if (!desktop.matches) {
            setNavCollapsed(false);
            const menu = document.querySelector('#nav-toggle');
            if (menu) menu.checked = false;
            return;
        }

        setNavCollapsed(false);
        links.setAttribute('data-js-nav-measure', '');
        const needed = links.offsetWidth;
        links.removeAttribute('data-js-nav-measure');
        const cs = getComputedStyle(header);
        const gap = parseFloat(cs.columnGap) || 0;
        const padding = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0);
        const available = header.clientWidth - padding - brand.offsetWidth - actions.offsetWidth - gap * 2;
        const fits = needed <= available;
        setNavCollapsed(!fits);
        if (fits) {
            const menu = document.querySelector('#nav-toggle');
            if (menu) menu.checked = false;
        }
    }

    function setNavCollapsed(collapsed) {
        document.documentElement.classList.toggle('nav-collapsed', collapsed);
    }

    let pending = 0;
    function schedule() {
        if (pending) return;
        pending = window.requestAnimationFrame(() => {
            pending = 0;
            update();
        });
    }

    window.addEventListener('resize', schedule);
    window.addEventListener('load', schedule);
    schedule();
})();

document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    const menu = document.querySelector('#nav-toggle');
    if (menu?.checked) {
        menu.checked = false;
        menu.focus();
    }
});
