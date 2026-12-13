// Collapsible filter panels (PR-11 item 101): the panel ships open so
// no-JS and desktop users see the filters; at phone widths it starts
// collapsed and the summary toggles it.
(function () {
  'use strict';
  if (!window.matchMedia('(max-width: 640px)').matches) { return; }
  document.querySelectorAll('details.auto-collapse').forEach(function (panel) {
    panel.removeAttribute('open');
  });
})();
