const scrollBox = document.querySelector('.scroll');
const filter = document.querySelector('#filter');
const noMatch = document.querySelector('.none');
const answer = document.querySelector('#answer');

const showMatches = () => {
  const text = filter.value.trim().normalize().toLowerCase();
  for (const project of document.querySelectorAll('.project')) {
    project.hidden = !project.querySelector('b').textContent.normalize().toLowerCase().includes(text);
  }
  const directories = [...document.querySelectorAll('section')];
  for (const directory of directories) {
    directory.hidden = text !== '' && !directory.querySelector('.error, .project:not([hidden])');
  }
  const isEmpty = directories.length > 0 && directories.every(({ hidden }) => hidden);
  const note = isEmpty ? 'No project matches.' : '';
  // A screen reader can read a text again that is only set again.
  if (noMatch.textContent !== note) noMatch.textContent = note;
};
filter.addEventListener('input', showMatches);
showMatches();

const showNote = (text) => {
  const note = document.createElement('p');
  note.className = 'note';
  note.textContent = text;
  answer.replaceChildren(note);
};

// One agent starts at a time. The page stays busy until the browser has left it for the
// pane of the agent, so that another tap doesn't start a second one.
let isStarting = false;
document.addEventListener('htmx:config:request', ({ detail }) => {
  const { columns, rows } = measureScreen(scrollBox);
  detail.ctx.request.body.set('columns', columns);
  detail.ctx.request.body.set('rows', rows);
});
document.addEventListener('htmx:before:request', (event) => {
  if (isStarting) {
    event.preventDefault();
    return;
  }
  isStarting = true;
  showNote('Starting the agent.');
});
document.addEventListener('htmx:after:swap', () => { isStarting = false; });
const showFailure = () => {
  isStarting = false;
  showNote('No answer from the server. Check the list of sessions before you try again.');
};
document.addEventListener('htmx:error', showFailure);
document.addEventListener('htmx:after:request', ({ detail }) => {
  if (detail.ctx.response.status >= 400) showFailure();
});
// The browser can keep the page as it was left for the Back button.
addEventListener('pageshow', ({ persisted }) => {
  if (persisted) location.reload();
});
