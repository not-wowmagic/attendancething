// Poster print button: external script (CSP blocks inline handlers).
(function () {
  'use strict';
  var btn = document.getElementById('print-poster');
  if (btn) {
    btn.addEventListener('click', function () { window.print(); });
  }
})();
