const escapeHtml = (value) => String(value).replace(/[&<>'"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;',"'":'&#39;','"':'&quot;'}[c]));
async function refreshDashboard() {
  try {
    const response = await fetch('/admin/dashboard.json', {cache: 'no-store'});
    if (!response.ok) return;
    const data = await response.json();
    for (const key of ['expected', 'present', 'late', 'remaining', 'rate']) document.getElementById(key).textContent = data[key];
    document.getElementById('server-time').textContent = data.server_time;
    document.getElementById('recent-body').innerHTML = data.recent.length ? data.recent.map(row => `<tr><td><strong>${escapeHtml(row.name)}</strong><small>${escapeHtml(row.number)}</small></td><td>${escapeHtml(row.time)}</td><td><span class="status ${escapeHtml(row.status.toLowerCase())}">${escapeHtml(row.status)}</span></td></tr>`).join('') : '<tr><td colspan="3">No check-ins yet.</td></tr>';
    document.getElementById('program-groups').innerHTML = data.groups.length ? data.groups.map(group => `<div><span>${escapeHtml(group.name)}</span><strong>${group.count}</strong></div>`).join('') : '<p>No attendance data yet.</p>';
  } catch (_) { /* The next poll recovers after a brief local-network interruption. */ }
}
refreshDashboard();
setInterval(refreshDashboard, 5000);

