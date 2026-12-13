// Dashboard live poll: refreshes /admin/dashboard.json every 5 seconds.
// Every server value is written with textContent (never innerHTML), so a
// student name or program cannot inject markup. Updates are text-only and
// the stylesheet disables transitions under prefers-reduced-motion, so
// there is no motion to suppress here. The polite live region announces a
// totals summary only when the values change, at most once every 30s, so
// screen readers are not spammed by the 5s poll.
(function () {
  'use strict';

  var POLL_MS = 5000;

  function setText(id, value) {
    var el = document.getElementById(id);
    if (el) { el.textContent = value; }
  }

  function cell(row, text, label) {
    var td = document.createElement('td');
    td.textContent = text;
    if (label) { td.setAttribute('data-label', label); }
    row.appendChild(td);
    return td;
  }

  function renderRecent(rows) {
    var body = document.getElementById('recent-body');
    if (!body) { return; }
    body.textContent = '';
    if (!rows.length) {
      var empty = document.createElement('tr');
      var td = cell(empty, 'No check-ins yet.');
      td.colSpan = 4;
      body.appendChild(empty);
      return;
    }
    rows.forEach(function (entry) {
      var tr = document.createElement('tr');
      var nameCell = document.createElement('td');
      nameCell.setAttribute('data-label', 'Student');
      var strong = document.createElement('strong');
      strong.textContent = entry.name;
      var small = document.createElement('small');
      small.textContent = entry.number;
      nameCell.appendChild(strong);
      nameCell.appendChild(small);
      tr.appendChild(nameCell);
      cell(tr, entry.time, 'Time In');
      cell(tr, entry.time_out || '', 'Time Out');
      var statusCell = document.createElement('td');
      statusCell.setAttribute('data-label', 'Status');
      var badge = document.createElement('span');
      badge.className = 'status ' + String(entry.status).toLowerCase();
      badge.textContent = entry.status;
      statusCell.appendChild(badge);
      tr.appendChild(statusCell);
      body.appendChild(tr);
    });
  }

  function renderGroups(groups) {
    var box = document.getElementById('program-groups');
    if (!box) { return; }
    box.textContent = '';
    if (!groups.length) {
      var empty = document.createElement('p');
      empty.textContent = 'No attendance data yet.';
      box.appendChild(empty);
      return;
    }
    var max = 0;
    groups.forEach(function (group) { if (group.count > max) { max = group.count; } });
    groups.forEach(function (group) {
      var row = document.createElement('div');
      var label = document.createElement('span');
      label.textContent = group.name;
      var track = document.createElement('span');
      track.className = 'bar-track';
      track.setAttribute('aria-hidden', 'true');
      var fill = document.createElement('span');
      fill.className = 'bar-fill';
      fill.style.width = (max > 0 ? Math.round((group.count / max) * 100) : 0) + '%';
      track.appendChild(fill);
      var count = document.createElement('strong');
      count.textContent = group.count;
      row.appendChild(label);
      row.appendChild(track);
      row.appendChild(count);
      box.appendChild(row);
    });
  }

  function dashboardURL() {
    var id = new URLSearchParams(window.location.search).get('event_id');
    return '/admin/dashboard.json' + (id ? '?event_id=' + encodeURIComponent(id) : '');
  }

  var lastAnnounced = '';
  var lastAnnounceAt = 0;
  var ANNOUNCE_MS = 30000;
  var seeded = false;
  function announce(data) {
    var summary = 'Present ' + data.present + ', late ' + data.late +
      ', not checked in ' + data.remaining + ', attendance rate ' + data.rate + '%.';
    if (!seeded) {
      // First poll: the server-rendered totals are already on screen, so
      // seed the baseline silently instead of announcing unchanged values.
      seeded = true;
      lastAnnounced = summary;
      lastAnnounceAt = Date.now();
      return;
    }
    if (summary === lastAnnounced) { return; }
    var now = Date.now();
    if (now - lastAnnounceAt < ANNOUNCE_MS) { return; }
    var live = document.getElementById('dashboard-live');
    if (!live) { return; }
    live.textContent = summary;
    lastAnnounced = summary;
    lastAnnounceAt = now;
  }

  function refresh() {
    fetch(dashboardURL(), { cache: 'no-store', credentials: 'same-origin' })
      .then(function (response) {
        if (!response.ok) { return null; }
        return response.json();
      })
      .then(function (data) {
        if (!data) { return; }
        ['expected', 'present', 'late', 'remaining', 'rate'].forEach(function (key) {
          setText(key, data[key]);
        });
        setText('server-time', data.server_time);
        announce(data);
        renderRecent(data.recent || []);
        renderGroups(data.groups || []);
      })
      .catch(function () {
        // A brief local-network interruption: the next poll recovers.
      });
  }

  refresh();
  window.setInterval(refresh, POLL_MS);
})();
