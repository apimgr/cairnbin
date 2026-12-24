(function () {
    'use strict';

    var root = document.getElementById('app');
    if (!root || !window.SwaggerUIBundle || !window.SwaggerUIStandalonePreset) {
        return;
    }

    window.SwaggerUIBundle({
        url: root.dataset.specUrl,
        validatorUrl: null,
        dom_id: '#app',
        deepLinking: true,
        presets: [window.SwaggerUIBundle.presets.apis, window.SwaggerUIStandalonePreset],
        layout: 'StandaloneLayout'
    });
})();
