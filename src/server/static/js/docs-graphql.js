(function () {
    'use strict';

    var root = document.getElementById('graphiql');
    var vendor = window.CairnbinGraphiQL;
    if (!root || !vendor) {
        return;
    }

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

    var view = vendor.React.createElement(vendor.GraphiQL, {fetcher: fetcher});
    vendor.createRoot(root).render(view);
})();
