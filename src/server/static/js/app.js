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

function showReconnectBanner() {
    const slot = bannerSlot();
    if (!slot || reconnectBanner) return;
    reconnectBanner = document.createElement('div');
    reconnectBanner.id = 'server-reconnecting-banner';
    reconnectBanner.className = 'site-banner site-banner-warning';
    reconnectBanner.setAttribute('role', 'status');
    reconnectBanner.setAttribute('aria-live', 'polite');
    const message = document.createElement('span');
    message.className = 'site-banner-text';
    message.textContent = t('reconnecting');
    reconnectBanner.appendChild(message);
    slot.appendChild(reconnectBanner);
}

function clearReconnectBanner() {
    if (reconnectBanner) reconnectBanner.remove();
    reconnectBanner = null;
}

function showBuildUpdateBanner() {
    const slot = bannerSlot();
    if (!slot || buildUpdateBanner) return;
    buildUpdateBanner = document.createElement('div');
    buildUpdateBanner.id = 'build-update-banner';
    buildUpdateBanner.className = 'site-banner site-banner-info';
    buildUpdateBanner.setAttribute('role', 'status');
    buildUpdateBanner.setAttribute('aria-live', 'polite');
    const message = document.createElement('span');
    message.className = 'site-banner-text';
    message.textContent = t('update_available');
    const reload = document.createElement('button');
    reload.type = 'button';
    reload.className = 'btn btn-primary';
    reload.textContent = t('update_now');
    reload.addEventListener('click', () => reloadForNewBuild(true));
    buildUpdateBanner.append(message, reload);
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

// ─── i18n ─────────────────────────────────────────────────────────────────────

// English fallback strings for the few messages this script generates at
// runtime. The server embeds the active-locale bundle as an inert JSON
// script block (id="pb-i18n-data") rather than an executable inline
// <script>, per project rules (no inline JS). This map is used when that
// bundle is absent or a key is missing (e.g. cached page, no template).
const I18N_FALLBACK = {
    update_available: 'A new version is available.',
    update_now: 'Update Now',
    reconnecting: 'Reconnecting to the server…',
    dismiss: 'Dismiss',
    pwa_offline_title: 'Offline',
    pwa_offline_heading: 'You are offline',
    pwa_offline_body: 'This page is not available while you are offline. Check your internet connection and try again.',
    pwa_offline_unavailable_title: 'Unavailable',
    pwa_offline_unavailable_heading: 'This page could not be loaded',
    pwa_offline_unavailable_body: 'The site did not respond. It may be restarting; this page tries again automatically.',
    pwa_offline_retry: 'Try Again',
    copied: 'Copied!',
    copy: 'Copy',
    api_error: 'API error',
    creating: 'Creating…',
    saving: 'Saving…',
    submitting: 'Submitting…',
    deleting: 'Deleting…',
    sending: 'Sending…',
    searching: 'Searching…',
    uploading: 'Uploading…',
    working: '…',
    offline: 'You are offline',
    content_link_label: 'Target URL',
    failed: 'Failed',
    running: 'Running…',
    load_spec_failed: 'Failed to load spec',
    invalid_variables: 'Invalid variables JSON',
    cancel: 'Cancel',
    save: 'Save',
    cookie_essential: 'Essential',
    cookie_preferences: 'Preferences',
    cookie_analytics: 'Analytics',
    cookie_desc_essential: 'Required for the site to function.',
    cookie_desc_preferences: 'Remember theme and language.',
    cookie_desc_analytics: 'Anonymous usage statistics.',
    manage_preferences: 'Manage Preferences',
};

// loadI18nBundle parses the server-rendered inert template into a plain object.
// Returns {} when the block is absent or unparsable, so callers always fall back to I18N_FALLBACK.
function loadI18nBundle() {
    const el = document.getElementById('pb-i18n-data');
    if (!el) return {};
    try {
        return JSON.parse((el.content ? el.content.textContent : el.textContent) || '{}');
    } catch (_) {
        return {};
    }
}

const PB_I18N = loadI18nBundle();

// t returns the localized string for key, falling back to English.
function t(key) {
    return PB_I18N[key] || I18N_FALLBACK[key] || key;
}

function showBootOfflineFallback() {
    document.title = t('pwa_offline_title');
    document.documentElement.lang = document.documentElement.lang || 'en';
    const main = document.createElement('main');
    const heading = document.createElement('h1');
    const message = document.createElement('p');
    const reload = document.createElement('a');
    heading.textContent = t('pwa_offline_heading');
    message.textContent = t('pwa_offline_body');
    reload.href = window.location.href;
    reload.textContent = t('pwa_offline_retry');
    main.append(heading, message, reload);
    document.body.replaceChildren(main);
}

function storeOfflineCopy() {
    if (!('caches' in window)) return;
    const copy = {
        lang: document.documentElement.lang || 'en',
        dir: document.documentElement.dir || 'ltr',
        title: t('pwa_offline_title'),
        heading: t('pwa_offline_heading'),
        message: t('pwa_offline_body'),
        unavailable_title: t('pwa_offline_unavailable_title'),
        unavailable_heading: t('pwa_offline_unavailable_heading'),
        unavailable_message: t('pwa_offline_unavailable_body'),
        reload: t('pwa_offline_retry')
    };
    caches.open('cairnbin-offline-strings').then(cache => cache.put(
        '/offline-strings.json',
        new Response(JSON.stringify(copy), { headers: { 'Content-Type': 'application/json' } })
    )).catch(() => {});
}

storeOfflineCopy();

// ─── Toast Notifications ─────────────────────────────────────────────────────

// getToastContainer returns the shared notification container, creating it if missing.
function getToastContainer() {
    var container = document.querySelector('[data-js-toast-container]');
    if (!container) {
        container = document.createElement('div');
        container.className = 'toast-container';
        container.setAttribute('data-js-toast-container', '');
        document.body.appendChild(container);
    }
    return container;
}

// Auto-dismiss durations are rendered from server.notifications.webui.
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
    const toast = toastQueue.shift();
    getToastContainer().prepend(toast);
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
    var toastType = type || 'info';
    var toast = document.createElement('div');
    toast.className = 'toast toast-' + toastType;
    toast.setAttribute('role', 'alert');
    toast.setAttribute('aria-live', 'polite');
    toast.dataset.toast = 'true';

    var icon = document.createElement('span');
    icon.className = 'toast-icon';
    icon.setAttribute('aria-hidden', 'true');
    icon.textContent = TOAST_ICONS[toastType] || TOAST_ICONS.info;

    var msg = document.createElement('span');
    msg.className = 'toast-message';
    msg.textContent = message;

    var close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', t('dismiss'));
    close.innerHTML = '&times;';
    close.addEventListener('click', function (event) {
        event.stopPropagation();
        dismissToast(toast);
    });

    toast.append(icon, msg, close);
    toast.addEventListener('click', function () { dismissToast(toast); });

    var duration = requestedDuration === undefined ? TOAST_DURATIONS[toastType] : Number(requestedDuration);
    if (duration === undefined || !Number.isFinite(duration) || duration < 0) duration = TOAST_DURATIONS.info;
    toast.__toastDuration = duration;
    if (duration > 0) {
        var progress = document.createElement('progress');
        progress.className = 'toast-progress';
        progress.max = duration;
        progress.value = duration;
        progress.setAttribute('aria-hidden', 'true');
        toast.__toastProgress = progress;
        toast.appendChild(progress);
        toast.addEventListener('mouseenter', function () { pauseToastTimer(toast); });
        toast.addEventListener('mouseleave', function () { resumeToastTimer(toast); });
    }

    if (visibleToastCount() >= TOAST_MAX_VISIBLE) {
        toastQueue.push(toast);
        return;
    }
    getToastContainer().prepend(toast);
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
        try {
            const registration = await navigator.serviceWorker.register(`${APP_BASE_PATH}/sw.js`, {
                scope: `${APP_BASE_PATH}/`
            });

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
                showUpdateBanner(registration);
            }

            // Check for SW updates hourly when the app is active.
            setInterval(() => { registration.update(); }, 60 * 60 * 1000);
        } catch (_) {
            // Service worker unavailable — not an error condition.
        }
    });

}

// showUpdateBanner places the update prompt after server-rendered announcements.
function showUpdateBanner(registration) {
    const installed = window.matchMedia('(display-mode: standalone)').matches || window.navigator.standalone === true;
    if (!installed || buildUpdateBanner) return;
    if (document.getElementById('sw-update-banner')) return;
    const banner = document.createElement('div');
    banner.id = 'sw-update-banner';
    banner.className = 'site-banner site-banner-info';
    banner.setAttribute('role', 'status');
    banner.setAttribute('aria-live', 'polite');

    const msg = document.createElement('span');
    msg.textContent = t('update_available');

    const applyBtn = document.createElement('button');
    applyBtn.className = 'btn btn-primary';
    applyBtn.textContent = t('update_now');
    applyBtn.addEventListener('click', applyUpdate);

    const dismissBtn = document.createElement('button');
    dismissBtn.className = 'btn btn-secondary';
    dismissBtn.textContent = '✕';
    dismissBtn.setAttribute('aria-label', t('dismiss'));
    dismissBtn.addEventListener('click', () => banner.remove());

    banner.appendChild(msg);
    banner.appendChild(applyBtn);
    banner.appendChild(dismissBtn);
    const slot = document.getElementById('pwa-update-banner-slot');
    (slot || document.body).appendChild(banner);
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
    dlg.returnValue = '';
    dlg.addEventListener('close', function onClose() {
        dlg.removeEventListener('close', onClose);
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
    const indicator = document.createElement('div');
    indicator.className = 'toast toast-warning offline-indicator';
    indicator.setAttribute('data-js-offline-indicator', '');
    indicator.setAttribute('role', 'status');
    indicator.setAttribute('aria-live', 'polite');
    indicator.textContent = t('offline');
    getToastContainer().appendChild(indicator);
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
            try {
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
            }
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
                const copiedLabel = btn.getAttribute('data-copied-label') || t('copied');
                const restore = [];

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

// No-reload enhancement only — the POST /server/announcements/dismiss form fallback
// always works without this. Dismissal is keyed on the announcement id, so
// changing the id in server.yml resets dismissals for everyone.
document.addEventListener('DOMContentLoaded', () => {
    document.querySelectorAll('.site-banner .site-banner-dismiss').forEach((form) => {
        form.addEventListener('submit', (e) => {
            e.preventDefault();
            const id = form.elements.id.value;
            const match = document.cookie.match(/(?:^|;\s*)dismissed_announcements=([^;]*)/);
            const ids = match ? decodeURIComponent(match[1]).split(',').filter(Boolean) : [];
            if (!ids.includes(id)) ids.push(id);
            const value = encodeURIComponent(ids.join(','));
            const secure = location.protocol === 'https:' ? '; Secure' : '';
            document.cookie = `dismissed_announcements=${value}; path=/; max-age=${60 * 60 * 24 * 365}; SameSite=Lax${secure}`;
            const banner = form.closest('.site-banner');
            if (banner) banner.remove();
        });
    });
});

// ─── Submit button loading state ─────────────────────────────────────────────

function setSubmitBusy(form, busy) {
    Array.from(form.elements).filter(el => el.type === 'submit').forEach(btn => {
        const isInput = btn instanceof HTMLInputElement;
        if (busy) {
            btn.style.minWidth = `${btn.offsetWidth}px`;
            btn.setAttribute('aria-busy', 'true');
            btn.setAttribute('aria-disabled', 'true');
            const loadingText = btn.dataset.loadingText || t('submitting');
            if (loadingText) {
                if (isInput) {
                    btn.dataset.idleValue ??= btn.value;
                    if (!btn.name) btn.value = loadingText;
                    else {
                        btn.dataset.idleAriaLabel ??= btn.getAttribute('aria-label') || '';
                        btn.setAttribute('aria-label', loadingText);
                    }
                } else {
                    btn.dataset.idleHTML ??= btn.innerHTML;
                    btn.textContent = loadingText;
                }
            }
        } else {
            btn.removeAttribute('aria-busy');
            btn.removeAttribute('aria-disabled');
            if (isInput && btn.dataset.idleValue !== undefined) {
                btn.value = btn.dataset.idleValue;
                if (btn.name) {
                    if (btn.dataset.idleAriaLabel) btn.setAttribute('aria-label', btn.dataset.idleAriaLabel);
                    else btn.removeAttribute('aria-label');
                }
            } else if (!isInput && btn.dataset.idleHTML !== undefined) {
                btn.innerHTML = btn.dataset.idleHTML;
            }
            btn.style.minWidth = '';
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
        throw new Error(err.detail || err.error || t('api_error'));
    }
    const data = await response.json().finally(() => finishBuildAwareAction(response));
    return data;
}

// ─── Cookie consent & tracking (merged from consent.js) ───────────────────────

// Cairnbin — Cookie Consent & Tracking (PART 31)
// Progressive enhancement only. The banner is server-rendered and its forms POST
// to /server/consent; consent lives in the server-readable cookie_consent cookie
// (never localStorage). Analytics scripts are shipped inert inside
// <template id="pb-tracking-snippet"> and only activated here once the
// visitor's analytics consent is known.
//
// The consent config itself is embedded by the server as an inert JSON
// Template block (id="pb-consent-data") rather than an executable inline
// script, per project rules (no inline JS).

(function () {
    'use strict';

    // loadConsentConfig parses the server-rendered JSON config block.
    // Returns {} when absent or unparsable, matching prior window.PB_CONSENT
    // fallback behavior.
    function loadConsentConfig() {
        var el = document.getElementById('pb-consent-data');
        if (!el) return {};
        try {
            return JSON.parse((el.content ? el.content.textContent : el.textContent) || '{}');
        } catch (e) {
            return {};
        }
    }

    var cfg = loadConsentConfig();

    // ─── Consent state ───────────────────────────────────────────────────────

    // readConsent returns the ConsentState from the cookie_consent cookie, or
    // null when absent/corrupt.
    function readConsent() {
        var m = document.cookie.match(/(?:^|;\s*)cookie_consent=([^;]+)/);
        if (!m) {
            return null;
        }
        try {
            var c = JSON.parse(decodeURIComponent(m[1]));
            return (typeof c === 'object' && c !== null) ? c : null;
        } catch (e) {
            return null;
        }
    }

    // writeConsent persists the ConsentState in the cookie_consent cookie and
    // applies it immediately.
    function writeConsent(consent) {
        var cookieState = {
            essential: true,
            preferences: !!consent.preferences,
            analytics: !!consent.analytics,
            timestamp: consent.timestamp || nowSeconds()
        };
        document.cookie = 'cookie_consent=' + encodeURIComponent(JSON.stringify(cookieState)) +
            '; path=/; max-age=31536000; samesite=lax';
        applyConsent(consent);
    }

    // nowSeconds returns the current UNIX time in seconds.
    function nowSeconds() {
        return Math.floor(Date.now() / 1000);
    }

    // ─── Tracking activation ─────────────────────────────────────────────────

    var trackingActivated = false;

    // activateTracking clones the inert tracking snippet into <head>, causing its
    // <script> elements to execute. Cloned template content does not run, so each
    // script node is recreated to trigger loading. Runs at most once.
    function activateTracking() {
        if (trackingActivated) {
            return;
        }
        var tpl = document.getElementById('pb-tracking-snippet');
        if (!tpl || !tpl.content) {
            return;
        }
        trackingActivated = true;
        var nodes = tpl.content.childNodes;
        for (var i = 0; i < nodes.length; i++) {
            var node = nodes[i];
            if (node.nodeType === 1 && node.tagName === 'SCRIPT') {
                var s = document.createElement('script');
                for (var a = 0; a < node.attributes.length; a++) {
                    var attr = node.attributes[a];
                    s.setAttribute(attr.name, attr.value);
                }
                s.text = node.textContent;
                document.head.appendChild(s);
            } else if (node.nodeType === 1) {
                document.head.appendChild(node.cloneNode(true));
            }
        }
    }

    // applyConsent enacts a ConsentState by loading analytics when allowed.
    function applyConsent(consent) {
        if (consent.analytics && cfg.analyticsConfigured) {
            activateTracking();
        }
    }

    // ─── CCPA "Do Not Sell" ──────────────────────────────────────────────────

    // applyCCPAOptOut records the opt-out cookie and blocks data sharing.
    function applyCCPAOptOut() {
        document.cookie = 'ccpa_opt_out=true; path=/; max-age=31536000; samesite=lax';
    }

    // ccpaDoNotSell opts the visitor out of data sales and declines non-essential
    // cookies (CCPA right-to-opt-out).
    function ccpaDoNotSell() {
        applyCCPAOptOut();
        writeConsent({
            essential: true,
            preferences: false,
            analytics: false,
            ccpaOptOut: true,
            timestamp: nowSeconds()
        });
        hideBanner();
    }

    // ─── DOM helpers ─────────────────────────────────────────────────────────

    function el(tag, attrs, text) {
        var node = document.createElement(tag);
        if (attrs) {
            Object.keys(attrs).forEach(function (k) {
                node.setAttribute(k, attrs[k]);
            });
        }
        if (text != null) {
            node.textContent = text;
        }
        return node;
    }

    // ─── Consent banner ──────────────────────────────────────────────────────

    function hideBanner() {
        var banner = document.getElementById('cookie-consent');
        if (banner && banner.parentNode) {
            banner.parentNode.removeChild(banner);
        }
    }

    // bindBanner intercepts the server-rendered banner forms so a JS-capable
    // browser skips the reload; without JS the forms POST to /server/consent.
    function bindBanner() {
        var forms = document.querySelectorAll('#cookie-consent form');
        for (var i = 0; i < forms.length; i++) {
            forms[i].addEventListener('submit', function (ev) {
                ev.preventDefault();
                var accepted = ev.target.elements.choice.value === 'accept';
                writeConsent({
                    essential: true,
                    preferences: accepted,
                    analytics: accepted && !!cfg.analyticsConfigured,
                    timestamp: nowSeconds()
                });
                hideBanner();
            });
        }
    }

    // ─── Preferences modal ───────────────────────────────────────────────────

    var modalEl = null;
    var modalTrigger = null;
    var modalInitial = null;

    // closePreferences closes and removes the native <dialog>, then returns
    // focus to the control that opened it.
    function closePreferences() {
        if (!modalEl) {
            return;
        }
        var dlg = modalEl;
        modalEl = null;
        if (dlg.open) {
            dlg.close();
        }
        if (dlg.parentNode) {
            dlg.parentNode.removeChild(dlg);
        }
        if (modalTrigger && typeof modalTrigger.focus === 'function') {
            modalTrigger.focus();
        }
        modalTrigger = null;
        modalInitial = null;
    }

    function requestClosePreferences() {
        if (!modalEl) return;
        var pref = document.getElementById('pref-preferences');
        var analytics = document.getElementById('pref-analytics');
        var changed = !!modalInitial && ((pref && pref.checked) !== modalInitial.preferences
            || (analytics && analytics.checked) !== modalInitial.analytics);
        if (!changed) {
            closePreferences();
            return;
        }

        var confirmDialog = el('dialog', {
            class: 'confirm-dialog',
            'aria-labelledby': 'consent-discard-title',
            'aria-describedby': 'consent-discard-message'
        });
        confirmDialog.appendChild(el('h2', { id: 'consent-discard-title', class: 'confirm-dialog-title' }, t('unsaved_changes_title')));
        confirmDialog.appendChild(el('p', { id: 'consent-discard-message' }, t('unsaved_changes')));
        var actions = el('div', { class: 'confirm-dialog-actions' });
        var stay = el('button', { type: 'button', class: 'btn btn-secondary' }, t('cancel'));
        var discard = el('button', { type: 'button', class: 'btn btn-danger' }, t('discard_changes'));
        stay.addEventListener('click', function () { confirmDialog.close(); });
        discard.addEventListener('click', function () {
            confirmDialog.close();
            closePreferences();
        });
        actions.append(stay, discard);
        confirmDialog.appendChild(actions);
        confirmDialog.addEventListener('close', function () {
            confirmDialog.remove();
        });
        document.body.appendChild(confirmDialog);
        confirmDialog.showModal();
        stay.focus();
    }

    // categoryRow builds one cookie-category toggle row.
    function categoryRow(id, label, description, checked, locked) {
        var row = el('div', { class: 'form-group' });
        var head = el('label', { class: 'check', for: id });
        var input = el('input', { type: 'checkbox', id: id, class: 'check-box' });
        if (id === 'pref-preferences') input.name = 'consent_preferences';
        if (id === 'pref-analytics') input.name = 'consent_analytics';
        input.value = 'on';
        if (checked) {
            input.checked = true;
        }
        if (locked) {
            input.checked = true;
            input.disabled = true;
        }
        head.appendChild(input);
        head.appendChild(el('span', { class: 'check-label' }, label));
        row.appendChild(head);
        if (description) {
            row.appendChild(el('p', { class: 'form-group-help' }, description));
        }
        return row;
    }

    // openPreferences renders the granular preferences modal as a native
    // <dialog>: showModal() supplies the focus trap, Escape-to-close and
    // backdrop; focus returns to the trigger on close.
    function openPreferences() {
        if (!window.HTMLDialogElement || !HTMLDialogElement.prototype.showModal) {
            return false;
        }
        if (modalEl) {
            return true;
        }
        var current = readConsent() || {
            preferences: !!cfg.defaultPreferences,
            analytics: !!cfg.defaultAnalytics
        };
        modalInitial = { preferences: !!current.preferences, analytics: !!current.analytics };
        var desc = cfg.descriptions || {};
        var title = cfg.preferencesText || t('manage_preferences');

        modalTrigger = document.activeElement;
        var dialog = el('dialog', {
            id: 'cookie-preferences-modal',
            class: 'modal',
            'aria-labelledby': 'cookie-preferences-title'
        });
        dialog.appendChild(el('h2', { id: 'cookie-preferences-title' }, title));

        var csrfMeta = document.querySelector('meta[name="csrf-token"]');
        var prefixMeta = document.querySelector('meta[name="asset-prefix"]');
        var form = el('form', {
            method: 'post',
            action: (prefixMeta ? prefixMeta.content : '') + '/server/consent'
        });
        form.appendChild(el('input', { type: 'hidden', name: 'csrf_token', value: csrfMeta ? csrfMeta.content : '' }));
        form.appendChild(el('input', { type: 'hidden', name: 'choice', value: 'save' }));
        form.appendChild(categoryRow('pref-essential', t('cookie_essential'),
            desc.essential || t('cookie_desc_essential'), true, true));
        form.appendChild(categoryRow('pref-preferences', t('cookie_preferences'),
            desc.preferences || t('cookie_desc_preferences'), !!current.preferences, false));

        if (cfg.analyticsConfigured) {
            form.appendChild(categoryRow('pref-analytics', t('cookie_analytics'),
                desc.analytics || t('cookie_desc_analytics'), !!current.analytics, false));
        }

        var actions = el('div', { class: 'modal-actions' });
        var cancelBtn = el('button', { type: 'button', class: 'btn btn-secondary' }, t('cancel'));
        cancelBtn.addEventListener('click', requestClosePreferences);
        var saveBtn = el('button', { type: 'submit', class: 'btn btn-primary' }, t('save'));
        actions.appendChild(cancelBtn);
        actions.appendChild(saveBtn);
        form.appendChild(actions);
        dialog.appendChild(form);

        // Escape asks before discarding changed consent preferences.
        dialog.addEventListener('cancel', function (event) {
            event.preventDefault();
            requestClosePreferences();
        });

        // Native close events can still occur through platform behavior.
        dialog.addEventListener('close', function () {
            if (modalEl === dialog) {
                closePreferences();
            }
        });
        modalEl = dialog;
        dialog.__requestClose = requestClosePreferences;
        document.body.appendChild(dialog);
        dialog.showModal();
        saveBtn.focus();
        return true;
    }

    // ─── Init ────────────────────────────────────────────────────────────────

    function init() {
        // Honor a prior CCPA opt-out immediately.
        if (/(?:^|;\s*)ccpa_opt_out=true/.test(document.cookie)) {
            applyCCPAOptOut();
        }

        var consent = readConsent();
        if (consent) {
            applyConsent(consent);
        } else {
            bindBanner();
        }

        // Expose the preferences modal so any page (e.g. /server/privacy) can
        // reopen it via a "Manage Preferences" control.
        window.pbShowCookiePreferences = openPreferences;

        // Intercept the CCPA opt-out form (POST /server/ccpa) to skip the
        // reload; the opt-in variant stays a server round-trip because it
        // must clear the cookie server-side.
        var ccpaForms = document.querySelectorAll('form[action$="/server/ccpa"]');
        for (var j = 0; j < ccpaForms.length; j++) {
            ccpaForms[j].addEventListener('submit', function (ev) {
                if (ev.target.elements.choice && ev.target.elements.choice.value === 'opt-out') {
                    ev.preventDefault();
                    ccpaDoNotSell();
                    setSubmitBusy(ev.target, false);
                }
            });
        }

        // Wire any server-rendered "Manage Preferences" trigger.
        var triggers = document.querySelectorAll('[data-js-cookie-preferences]');
        for (var i = 0; i < triggers.length; i++) {
            triggers[i].addEventListener('click', function (ev) {
                if (openPreferences()) ev.preventDefault();
            });
        }
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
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
    const linkLabel = t('content_link_label') || textLabel;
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

// ─── Swagger UI viewer ─────────────────────────────────────────────────────
// Presence-gated: no-ops on every page except /server/docs/swagger. Moved out
// of src/swagger/swagger.go's HTML string builder — the CSP ships
// script-src 'self' only (no inline scripts) and PART 16 requires all JS to
// live in this single file.
(function () {
    const app = document.getElementById('app');
    if (!app || !app.classList.contains('swagger-ui')) {
        return;
    }
    const specURL = app.dataset.specUrl;

    // Theming is server-rendered (class="theme-{mode}" on <html>, from the
    // project-wide `theme` cookie) and the toggle is a no-JS POST form to
    // /server/preferences — see src/swagger/swagger.go renderUI. No client-side theme
    // state is kept here.

    function esc(s) {
        return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
    }

    function statusClass(code) {
        if (code >= 200 && code < 300) return 'status-2xx';
        if (code >= 400 && code < 500) return 'status-4xx';
        return 'status-5xx';
    }

    function schemaSnippet(schema) {
        if (!schema) return '';
        try {
            return JSON.stringify(schema, null, 2);
        } catch (e) {
            return '';
        }
    }

    function renderParam(p) {
        return '<tr>' +
            '<td><span class="param-name">' + esc(p.name) + '</span> <span class="param-in">(' + esc(p.in) + ')</span></td>' +
            '<td>' + (p.required ? '<span class="param-req">required</span>' : '<span class="param-optional">optional</span>') + '</td>' +
            '<td>' + esc(p.description || '') + '</td>' +
            '<td><code class="param-type">' + esc((p.schema && p.schema.type) || '') + '</code></td>' +
            '</tr>';
    }

    function renderResponse(code, resp) {
        const sc = statusClass(parseInt(code, 10));
        let schema = '';
        if (resp.content) {
            const ct = Object.keys(resp.content)[0];
            if (ct && resp.content[ct] && resp.content[ct].schema) {
                schema = '<div class="body-schema">' + esc(schemaSnippet(resp.content[ct].schema)) + '</div>';
            }
        }
        return '<div class="response-block">' +
            '<span class="status-code ' + sc + '">' + esc(code) + '</span>' +
            '<div><div>' + esc(resp.description || '') + '</div>' + schema + '</div>' +
            '</div>';
    }

    function renderOp(method, path, op, idx) {
        const id = 'op-' + idx;
        const params = (op.parameters || []).map(renderParam).join('');
        const paramSection = params ? '<div class="section-title">Parameters</div><table class="param-table"><thead><tr><th>Name</th><th>Required</th><th>Description</th><th>Type</th></tr></thead><tbody>' + params + '</tbody></table>' : '';

        let bodySection = '';
        if (op.requestBody && op.requestBody.content) {
            const ct = Object.keys(op.requestBody.content)[0];
            const schema = ct && op.requestBody.content[ct] && op.requestBody.content[ct].schema ? op.requestBody.content[ct].schema : null;
            bodySection = '<div class="section-title">Request Body</div>';
            if (op.requestBody.description) {
                bodySection += '<p class="body-desc">' + esc(op.requestBody.description) + '</p>';
            }
            if (schema) {
                bodySection += '<div class="body-schema">' + esc(schemaSnippet(schema)) + '</div>';
            }
        }

        const responses = op.responses || {};
        const respSection = '<div class="section-title">Responses</div>' +
            Object.keys(responses).sort().map(function (c) { return renderResponse(c, responses[c]); }).join('');

        return '<div class="opblock" id="' + id + '">' +
            '<div class="opblock-summary" data-js-action="toggle-opblock" data-target="' + id + '">' +
            '<span class="method method-' + method.toLowerCase() + '">' + esc(method) + '</span>' +
            '<span class="opblock-path">' + esc(path) + '</span>' +
            '<span class="opblock-summary-desc">' + esc(op.summary || '') + '</span>' +
            '</div>' +
            '<div class="opblock-body">' +
            (op.description ? '<p class="op-desc">' + esc(op.description) + '</p>' : '') +
            paramSection + bodySection + respSection +
            '</div></div>';
    }

    // Event delegation for opblock expand/collapse — avoids per-row
    // addEventListener calls and inline onclick attributes (PART 16).
    app.addEventListener('click', function (e) {
        const summary = e.target.closest('[data-js-action="toggle-opblock"]');
        if (!summary) return;
        const block = document.getElementById(summary.dataset.target);
        if (block) {
            block.classList.toggle('open');
        }
    });

    function render(spec) {
        const tags = {};
        const paths = spec.paths || {};
        Object.keys(paths).forEach(function (path) {
            const item = paths[path];
            Object.keys(item).forEach(function (method) {
                const op = item[method];
                const tag = (op.tags && op.tags[0]) || 'other';
                if (!tags[tag]) tags[tag] = [];
                tags[tag].push({ method: method.toUpperCase(), path: path, op: op });
            });
        });

        const info = spec.info || {};
        const servers = (spec.servers || []).map(function (s) {
            return '<code>' + esc(s.url) + '</code>' + (s.description ? ' <span class="server-desc">— ' + esc(s.description) + '</span>' : '');
        }).join(', ');

        let html = '<div class="info-block"><strong>' + esc(info.title || '') + '</strong>' +
            (info.description ? '<p>' + esc(info.description) + '</p>' : '') + '</div>';
        if (servers) html += '<div class="servers"><strong>Server:</strong> ' + servers + '</div>';

        let idx = 0;
        Object.keys(tags).sort().forEach(function (tag) {
            html += '<div class="tag-section"><div class="tag-label">' + esc(tag) + '</div>';
            tags[tag].forEach(function (item) {
                html += renderOp(item.method, item.path, item.op, idx++);
            });
            html += '</div>';
        });

        html += '<footer>OpenAPI 3.0.3 · <a href="' + esc(specURL) + '">JSON spec</a></footer>';
        app.innerHTML = html;
    }

    appFetch(specURL)
        .then(function (r) { return r.json().finally(function () { finishBuildAwareAction(r); }); })
        .then(render)
        .catch(function (e) {
            app.innerHTML = '<p class="error-message">' + esc(t('load_spec_failed')) + ': ' + esc(String(e)) + '</p>';
        });
})();

// ─── GraphiQL viewer ────────────────────────────────────────────────────────
// Presence-gated: no-ops on every page except /server/docs/graphql. Moved out
// of src/graphql/graphql.go's HTML string builder for the same CSP/PART 16
// reasons as the Swagger UI viewer above.
(function () {
    const container = document.getElementById('graphiql');
    if (!container) {
        return;
    }
    const queryField = document.getElementById('query');
    const varsField = document.getElementById('vars');
    const result = document.getElementById('result');
    const apiURL = container.dataset.apiUrl || '/api/graphql';

    // Theming is server-rendered (class="theme-{mode}" on <html>, from the
    // project-wide `theme` cookie) and the toggle is a no-JS POST form to
    // /server/preferences — see src/graphql/graphql.go renderUI. No client-side theme
    // state is kept here.

    function showResult(data, isError) {
        result.textContent = JSON.stringify(data, null, 2);
        result.className = 'result-window' + (isError ? ' error' : '');
    }

    function runQuery() {
        const query = queryField.value;
        const varsRaw = varsField.value.trim();
        let variables = {};
        if (varsRaw) {
            try {
                variables = JSON.parse(varsRaw);
            } catch (e) {
                showResult({ errors: [{ message: t('invalid_variables') + ': ' + e.message }] }, true);
                return;
            }
        }
        result.textContent = t('running');
        result.className = 'result-window';
        appFetch(apiURL, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ query: query, variables: variables }),
        })
            .then(function (r) { return r.json().finally(function () { finishBuildAwareAction(r); }); })
            .then(function (data) { showResult(data, !!data.errors); })
            .catch(function (e) { showResult({ errors: [{ message: String(e) }] }, true); });
    }

    const runBtn = document.querySelector('[data-js-action="run-graphql-query"]');
    if (runBtn) {
        runBtn.addEventListener('click', runQuery);
    }

    document.addEventListener('keydown', function (e) {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
            e.preventDefault();
            runQuery();
        }
    });
})();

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
            error = document.createElement('span');
            error.id = el.id + '-error';
            error.className = 'form-group-error';
            error.setAttribute('role', 'alert');
            error.hidden = true;
            el.insertAdjacentElement('afterend', error);
        }
        var describedBy = (el.getAttribute('aria-describedby') || '').split(/\s+/).filter(Boolean);
        if (!describedBy.includes(error.id)) describedBy.push(error.id);
        el.setAttribute('aria-describedby', describedBy.join(' '));
        if (!el.hasAttribute('aria-invalid')) el.setAttribute('aria-invalid', 'false');

        function normalizeAndCheck() {
            if (el instanceof HTMLInputElement && el.type === 'password') {
                const hasEdgeWhitespace = el.value !== el.value.trim();
                el.setCustomValidity(hasEdgeWhitespace ? t('password_whitespace') : '');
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
                el.setCustomValidity(el.value !== el.value.trim() ? t('password_whitespace') : '');
            }
            if (el.getAttribute('aria-invalid') === 'true' && el.checkValidity()) {
                clearFieldError(el, error);
            }
        });

        // Native "invalid" event fires on submit attempt.
        el.addEventListener('invalid', function () {
            if (el instanceof HTMLInputElement && el.type === 'password' && el.value !== el.value.trim()) {
                el.setCustomValidity(t('password_whitespace'));
            }
            showFieldError(el, error);
        });
    });

    document.querySelectorAll('form').forEach(function (form) {
        form.addEventListener('submit', function (event) {
            var changed = false;
            form.querySelectorAll('input:not([type="hidden"]):not([type="submit"]):not([type="button"]):not([type="reset"]), textarea').forEach(function (el) {
                if (el instanceof HTMLInputElement && el.type === 'password') {
                    el.setCustomValidity(el.value !== el.value.trim() ? t('password_whitespace') : '');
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

document.querySelectorAll('.owner-token-form select[name="expires"], .owner-token-edit select[name="expires"]').forEach((select) => {
    const customDate = select.form?.querySelector('.owner-token-custom-date');
    if (!customDate) return;
    select.addEventListener('change', () => {
        customDate.open = select.value === 'custom';
    });
});
