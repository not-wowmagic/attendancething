// Destructive-action confirmation (PR-11 item 99): forms opt in with a
// data-confirm attribute; an external script is required because the CSP
// blocks inline handlers. Without JS the form still submits normally.
document.addEventListener('submit', (event) => {
  const form = event.target;
  if (form instanceof HTMLFormElement && form.hasAttribute('data-confirm')) {
    if (!window.confirm(form.getAttribute('data-confirm'))) {
      event.preventDefault();
    }
  }
});
