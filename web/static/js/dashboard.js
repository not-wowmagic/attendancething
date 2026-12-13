// Dashboard live poll: refreshes /admin/dashboard.json every 5 seconds.
// Every server value is written with textContent (never innerHTML), so a
// student name or program cannot inject markup. Updates are text-only, so
// there is no motion to suppress for prefers-reduced-motion; any future
// animation must check matchMedia('(prefers-reduced-motion: reduce)').
(function () {
  'use strict';

  var POLL_MS = 5000;

  function setText(id, value) {
    var el = document.getElementById(id);
    if (el) { el.textContent = value; }
  }

  function cell(row, text, tag) {
    var td = document.createElement(tag || 'td');
    td.textContent = text;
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
      var strong = document.createElement('strong');
      strong.textContent = entry.name;
      var small = document.createElement('small');
      small.textContent = entry.number;
      nameCell.appendChild(strong);
      nameCell.appendChild(small);
      tr.appendChild(nameCell);
      cell(tr, entry.time);
      cell(tr, entry.time_out || '');
      var statusCell = document.createElement('td');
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
    groups.forEach(function (group) {
      var row = document.createElement('div');
      var label = document.createElement('span');
      label.textContent = group.name;
      var count = document.createElement('strong');
      count.textContent = group.count;
      row.appendChild(label);
      row.appendChild(count);
      box.appendChild(row);
    });
  }

  function dashboardURL() {
    var id = new URLSearchParams(window.location.search).get('event_id');
    return '/admin/dashboard.json' + (id ? '?event_id=' + encodeURIComponent(id) : '');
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
