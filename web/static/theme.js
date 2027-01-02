// The theme that this browser keeps. The page waits for this script, so it never shows
// another theme first. Without a choice, the styles show theirs.
const showTheme = () => {
  const theme = localStorage.getItem('theme');
  if (theme) document.documentElement.dataset.theme = theme;
};
showTheme();
addEventListener('storage', ({ key }) => {
  if (key === 'theme') showTheme();
});
