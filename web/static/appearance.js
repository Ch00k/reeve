// The theme that this browser keeps. The page waits for this script, so it never shows
// another theme first. Without a choice, the styles show theirs.
const showTheme = () => {
  const theme = localStorage.getItem('theme');
  if (theme) document.documentElement.dataset.theme = theme;
};
showTheme();
// A page that the browser kept for the Back button doesn't run this script again.
addEventListener('pageshow', showTheme);
addEventListener('storage', ({ key }) => {
  if (key === 'theme') showTheme();
});

// Safari on iOS zooms into a field with a text below 16px unless the page limits the
// scale. Pinching still zooms there, but not in other browsers, so only iOS gets this.
if (CSS.supports('-webkit-touch-callout', 'none')) {
  document.querySelector('[name="viewport"]').content += ', maximum-scale=1';
}
