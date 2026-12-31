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

// The page stays scrolled where it is, or at the end once the reader is there.
let atEnd = true;
document.addEventListener('scroll', ({ target }) => {
  if (target === scrollBox()) atEnd = target.scrollTop + target.clientHeight > target.scrollHeight - 2;
}, true);
const keepAtEnd = () => {
  if (atEnd) scrollToEnd();
};
document.addEventListener('htmx:after:swap', keepAtEnd);
addEventListener('resize', keepAtEnd);

const offline = document.querySelector('.offline');
document.addEventListener('htmx:error', () => { offline.hidden = false; });
document.addEventListener('htmx:after:request', ({ detail }) => { offline.hidden = detail.ctx.response.status < 400; });

document.querySelector('.tabs [aria-current]')?.scrollIntoView({ inline: 'center' });
scrollToEnd();
