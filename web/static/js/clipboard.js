// Copy the one-time PIN (PR-11 item 100): graceful when the async
// clipboard API is unavailable (non-secure LAN origins); the admin can
// still select the printed PIN by hand.
(function () {
  'use strict';
  var btn = document.getElementById('copy-pin');
  var pin = document.getElementById('pin-value');
  if (!btn || !pin) { return; }
  btn.addEventListener('click', function () {
    var text = pin.textContent.trim();
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(function () {
        btn.textContent = 'Copied.';
      }, function () {
        btn.textContent = 'Copy failed. Select the PIN and copy it.';
      });
    } else {
      btn.textContent = 'Copy unavailable. Select the PIN and copy it.';
    }
  });
})();
