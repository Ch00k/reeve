// Asks for a new version of each part with a data-every attribute, in
// milliseconds, but only while the page is visible. htmx can do this alone only
// with a filter in hx-trigger, which needs eval.
for (const part of document.querySelectorAll('[data-every]')) {
  const update = () => {
    if (!document.hidden) part.dispatchEvent(new Event('update'));
  };
  setInterval(update, part.dataset.every);
  document.addEventListener('visibilitychange', update);
}

const scrollBox = () => document.querySelector('.scroll');
const scrollToEnd = () => scrollBox()?.scrollTo(0, scrollBox().scrollHeight);

// An update leaves the page scrolled where it was, or to the end if it was
// there.
let wasAtEnd;
document.addEventListener('htmx:before:swap', () => {
  const box = scrollBox();
  wasAtEnd = !box || box.scrollTop + box.clientHeight > box.scrollHeight - 2;
});
document.addEventListener('htmx:after:swap', () => {
  if (wasAtEnd) scrollToEnd();
});

const offline = document.querySelector('.offline');
document.addEventListener('htmx:error', () => { offline.hidden = false; });
document.addEventListener('htmx:after:request', () => { offline.hidden = true; });

document.querySelector('.tabs [aria-current]')?.scrollIntoView({ inline: 'center' });
scrollToEnd();
