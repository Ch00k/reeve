// Asks for a new version of each part with a data-every attribute, in
// milliseconds, but only while the page is visible. htmx can do this alone only
// with a filter in hx-trigger, which needs eval. A new version waits while text
// of the part is selected, as it would clear the selection.
for (const part of document.querySelectorAll('[data-every]')) {
  const isSelected = () => !getSelection().isCollapsed && getSelection().containsNode(part, true);
  const update = () => {
    if (!document.hidden && !isSelected()) part.dispatchEvent(new Event('update'));
  };
  part.addEventListener('htmx:before:swap', (event) => {
    if (isSelected()) event.preventDefault();
  });
  setInterval(update, part.dataset.every);
  document.addEventListener('visibilitychange', update);
}
