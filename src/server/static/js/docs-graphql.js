(function () {
    'use strict';

    var root = document.getElementById('graphiql');
    var vendor = window.CairnbinGraphiQL;
    if (!root || !vendor) {
        return;
    }

    window.MonacoEnvironment = {
        getWorker: function (_moduleId, label) {
            var worker = label === 'graphql' ? 'graphiql-graphql-worker.js' : label === 'json' ? 'graphiql-json-worker.js' : 'graphiql-editor-worker.js';
            return new Worker('/static/vendor/graphiql/' + worker);
        }
    };

    function fetcher(params) {
        return window.fetch(root.dataset.apiUrl, {
            method: 'POST',
            credentials: 'same-origin',
            headers: {'Content-Type': 'application/json', 'Accept': 'application/json'},
            body: JSON.stringify(params)
        }).then(function (response) {
            return response.json();
        });
    }

    var view = vendor.React.createElement(vendor.GraphiQL, {
        fetcher: fetcher,
        defaultEditorToolsVisibility: false
    });
    vendor.createRoot(root).render(view);
})();
