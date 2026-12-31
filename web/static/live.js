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

const scrollBox = () => document.querySelector('.scroll');
const scrollToEnd = () => scrollBox()?.scrollTo(0, scrollBox().scrollHeight);

// The page stays scrolled where it is, or at the end once the reader is there.
// In a conversation, the first message in sight stays in place while others come
// and go above it. Another view starts at its end.
let atEnd = true;
let place = {};
const markPlace = () => {
  const box = scrollBox();
  const edge = box?.getBoundingClientRect().top;
  const message = [...document.querySelectorAll('.talk > *')].find((m) => m.getBoundingClientRect().bottom > edge);
  place = { box, message, top: message?.getBoundingClientRect().top };
};
document.addEventListener('scroll', ({ target }) => {
  if (target !== scrollBox()) return;
  atEnd = target.scrollTop + target.clientHeight > target.scrollHeight - 2;
  markPlace();
}, true);
const keepPlace = () => {
  const box = scrollBox();
  if (box && (box !== place.box || box.scrollHeight <= box.clientHeight)) atEnd = true;
  if (atEnd) scrollToEnd();
  else if (place.message?.isConnected) box.scrollBy(0, place.message.getBoundingClientRect().top - place.top);
  markPlace();
};
document.addEventListener('htmx:before:swap', markPlace);
document.addEventListener('htmx:after:swap', keepPlace);
addEventListener('resize', keepPlace);

const offline = document.querySelector('.offline');
const showOffline = (lost) => {
  if (offline.hidden !== lost) return;
  offline.hidden = !lost;
  keepPlace();
};
document.addEventListener('htmx:error', () => showOffline(true));
document.addEventListener('htmx:after:request', ({ detail }) => showOffline(detail.ctx.response.status >= 400));

const showCurrentTab = () => document.querySelector('.tabs [aria-current]')?.scrollIntoView({ inline: 'center' });
addEventListener('resize', showCurrentTab);
showCurrentTab();
scrollToEnd();
markPlace();
