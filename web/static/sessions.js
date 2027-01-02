// The list of the sessions. An update brings it as the server makes it, with all
// sessions unfolded and all windows closed, so after each one the page applies again
// what the reader has chosen. The browser keeps which sessions are folded, by their
// names. What else is chosen stays while its tab is open.
const list = document.querySelector('[data-every]');
const scrollBox = document.querySelector('.scroll');
const filter = document.querySelector('#filter');
const jump = document.querySelector('.jump');
const noMatch = document.querySelector('.none');
const readFolded = () => new Set(JSON.parse(localStorage.getItem('folded')));
const kept = JSON.parse(sessionStorage.getItem('list')) ?? {};
const opened = new Set(kept.opened);
let onlyWaiting = Boolean(kept.onlyWaiting);
filter.value = kept.filter ?? '';

const setExpanded = (button, expanded, fixed) => {
  button.ariaExpanded = String(expanded);
  button.ariaDisabled = fixed ? 'true' : null;
};
const isWaiting = (agent) => 'waiting' in agent.dataset;
const showChoices = (focused = document.activeElement) => {
  // A window in two sessions has the same agents.
  const waiting = new Set([...list.querySelectorAll('[data-waiting]')].map(({ href }) => href)).size;
  if (!waiting && !list.querySelector('[data-may-wait]')) onlyWaiting = false;
  jump.hidden = !waiting && !onlyWaiting;
  jump.textContent = onlyWaiting ? 'Show all' : `${waiting} waiting`;
  jump.classList.toggle('on', onlyWaiting);
  const limits = list.querySelector('.lim');
  if (limits) limits.hidden = onlyWaiting;

  const text = filter.value.trim().toLowerCase();
  const matches = (box) => [...box.querySelectorAll('.nm, .title')]
    .some((name) => name.textContent.toLowerCase().includes(text));
  const folded = readFolded();
  for (const session of list.querySelectorAll('section')) {
    for (const box of session.querySelectorAll('.box')) {
      const agents = [...box.querySelectorAll('.ag')];
      for (const agent of agents) agent.hidden = onlyWaiting && !isWaiting(agent);
      box.hidden = !matches(box) || onlyWaiting && !agents.some(isWaiting);
      const button = box.querySelector('button.win');
      if (button) setExpanded(button, !onlyWaiting && opened.has(button.id), onlyWaiting);
    }
    session.hidden = !session.querySelector('.box:not([hidden])');
    // A reduced list shows all that it has.
    const isReduced = onlyWaiting || text !== '';
    setExpanded(session.querySelector('.ses button'), isReduced || !folded.has(session.dataset.name), isReduced);
  }
  const isEmpty = list.querySelector('section') && !list.querySelector('section:not([hidden])');
  const note = isEmpty ? 'No window matches.' : '';
  // A screen reader can read a text again that is only set again.
  if (noMatch.textContent !== note) noMatch.textContent = note;

  // What had the focus can be gone.
  if (focused && !focused.checkVisibility()) scrollBox.focus({ preventScroll: true });
};

list.addEventListener('click', ({ target }) => {
  const button = target.closest('[aria-expanded]:not([aria-disabled])');
  if (!button) return;
  if (button.matches('.win')) {
    if (!opened.delete(button.id)) opened.add(button.id);
    showChoices();
    return;
  }

  const session = button.closest('section');
  // Another tab can have changed what is folded.
  const folds = button.ariaExpanded === 'true';
  const folded = readFolded();
  if (folds) folded.add(session.dataset.name);
  else folded.delete(session.dataset.name);
  localStorage.setItem('folded', JSON.stringify([...folded]));
  showChoices();
  // The heading of a long session that is folded can be above what is in sight now.
  if (folds) session.scrollIntoView({ block: 'nearest' });
});
addEventListener('storage', ({ key }) => {
  if (key === 'folded') showChoices();
});
filter.addEventListener('input', () => showChoices());
jump.addEventListener('click', () => {
  onlyWaiting = !onlyWaiting;
  filter.value = '';
  showChoices();
  scrollBox.scrollTo(0, 0);
});

let focused;
list.addEventListener('htmx:before:swap', () => { focused = document.activeElement; });
list.addEventListener('htmx:after:swap', () => showChoices(focused));

const offline = document.querySelector('.offline');
list.addEventListener('htmx:error', () => { offline.hidden = false; });
list.addEventListener('htmx:after:request', ({ detail }) => { offline.hidden = detail.ctx.response.status < 400; });

showChoices();
scrollBox.scrollTop = kept.top ?? 0;
addEventListener('pagehide', () => {
  const choices = { opened: [...opened], onlyWaiting, filter: filter.value, top: scrollBox.scrollTop };
  sessionStorage.setItem('list', JSON.stringify(choices));
});

const themes = document.querySelector('#themes');
const markTheme = () => {
  const choice = themes.querySelector(`[value="${document.documentElement.dataset.theme}"]`);
  if (choice) choice.checked = true;
};
document.querySelector('.pick').addEventListener('click', () => {
  markTheme();
  themes.showModal();
});
addEventListener('storage', ({ key }) => {
  if (key === 'theme') markTheme();
});
themes.addEventListener('change', ({ target }) => {
  document.documentElement.dataset.theme = target.value;
  localStorage.setItem('theme', target.value);
});
themes.addEventListener('click', ({ target }) => {
  if (target === themes) themes.close();
});
