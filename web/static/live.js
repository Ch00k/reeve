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
// In a conversation, the paragraph at the upper edge stays in place while
// messages come and go above it, or the page gets another width. If none is there
// any more, the first one below does. Another view starts at its end, and takes
// over a focus that would be lost.
const paragraphs = '.me, .ai:not(:has(*)), .ai :is(p, li, pre, tr, h1, h2, h3, h4, h5, h6)';
let atEnd = true;
let place = {};
const markPlace = () => {
  const box = scrollBox();
  const edge = box?.getBoundingClientRect().top;
  const inSight = [...document.querySelectorAll(paragraphs)]
    .map((paragraph) => ({ paragraph, rect: paragraph.getBoundingClientRect() }))
    .filter(({ rect }) => rect.bottom > edge);
  // The last one that starts above the edge is the innermost.
  const atEdge = inSight.filter(({ rect }) => rect.top <= edge).reverse();
  const anchors = [...atEdge, ...inSight.filter(({ rect }) => rect.top > edge)];
  place = { box, anchors, focused: Boolean(box?.contains(document.activeElement)) };
};
document.addEventListener('scroll', ({ target }) => {
  if (target !== scrollBox()) return;
  atEnd = target.scrollTop + target.clientHeight > target.scrollHeight - 2;
  markPlace();
}, true);
const keepPlace = () => {
  const box = scrollBox();
  if (box !== place.box && place.focused && document.activeElement === document.body) {
    box?.focus({ preventScroll: true });
  }
  if (box && (box !== place.box || box.scrollHeight <= box.clientHeight)) atEnd = true;
  if (atEnd) scrollToEnd();
  else {
    const kept = place.anchors.find(({ paragraph }) => paragraph.isConnected);
    const moved = kept ? kept.paragraph.getBoundingClientRect().top - kept.rect.top : 0;
    // Without a move, this would still stop a smooth scroll.
    if (moved) box.scrollBy(0, moved);
  }
  markPlace();
};
document.addEventListener('htmx:before:swap', markPlace);

const offline = document.querySelector('.offline');
const showOffline = (lost) => {
  if (offline.hidden !== lost) return;
  offline.hidden = !lost;
  keepPlace();
};

// The text of the prompt box stays in the browser until the agent has it. It
// belongs to the conversation, or to the process of an agent without one. Once the
// conversation is known, that text moves to the end of its draft.
const live = document.querySelector('.live');
const answer = document.querySelector('#answer');
const send = document.querySelector('#send');
const { elements } = send;
const draftName = (process, conversation) => `draft-${conversation || process}`;
let shown = {};
const keepDraft = () => {
  if (elements.text.value) localStorage.setItem(shown.draft, elements.text.value);
  else localStorage.removeItem(shown.draft);
};
const showDraft = () => {
  if (!elements.process) return;
  const process = elements.process.value;
  const conversation = elements.conversation.value;
  const draft = draftName(process, conversation);
  if (draft === shown.draft) {
    // Another process can go on with the conversation.
    shown.process = process;
    return;
  }

  const early = localStorage.getItem(draftName(process));
  // The answer decides whether a text on its way still belongs to a draft.
  if (conversation && early && send.matches('.htmx-request')) return;
  if (conversation && early) {
    localStorage.setItem(draft, [localStorage.getItem(draft), early].filter(Boolean).join('\n'));
    localStorage.removeItem(draftName(process));
  }
  const text = localStorage.getItem(draft) ?? '';
  if (elements.text.value !== text) elements.text.value = text;
  shown = { process, conversation, draft };
};
const dropDraft = (request) => {
  const sent = request.get('text');
  const process = request.get('process');
  const conversation = request.get('conversation');
  const drafts = [draftName(process, conversation)];
  if (shown.process === process && (!conversation || shown.conversation === conversation)) {
    drafts.push(shown.draft);
    if (elements.text.value === sent) elements.text.value = '';
  }
  for (const draft of drafts) {
    if (localStorage.getItem(draft) === sent) localStorage.removeItem(draft);
  }
};

const fitText = () => {
  const box = scrollBox();
  const top = box?.scrollTop;
  elements.text.style.height = 'auto';
  elements.text.style.height = `${elements.text.scrollHeight + 2}px`;
  // While the text was low, the box was higher and could not scroll as far.
  if (box && box.scrollTop !== top) box.scrollTop = top;
  keepPlace();
};
elements.text.addEventListener('input', () => {
  keepDraft();
  answer.replaceChildren();
  fitText();
});
addEventListener('resize', fitText);
// Another tab can change or send the same draft.
addEventListener('storage', ({ key, newValue }) => {
  if (key !== shown.draft) return;
  elements.text.value = newValue ?? '';
  fitText();
});

const showScreen = () => {
  live.setAttribute('hx-get', `${live.getAttribute('hx-get').split('?')[0]}?view=screen`);
  history.replaceState(null, '', '?view=screen');
  live.dispatchEvent(new Event('update'));
};
document.addEventListener('htmx:after:swap', ({ target, detail }) => {
  if (target === live) showDraft();
  else {
    if (answer.querySelector('[data-arrived]')) dropDraft(detail.ctx.request.body);
    if (answer.querySelector('[data-shows-screen]')) showScreen();
  }
  fitText();
});

const showFailure = ({ target }, failed) => {
  if (target === live) showOffline(failed);
  else if (failed) {
    const note = document.createElement('p');
    note.className = 'note';
    note.textContent = 'No answer from the server. Check the screen before you try again.';
    answer.replaceChildren(note);
    keepPlace();
  }
};
document.addEventListener('htmx:error', (event) => showFailure(event, true));
document.addEventListener('htmx:after:request', (event) => showFailure(event, event.detail.ctx.response.status >= 400));

const showCurrentTab = () => document.querySelector('.tabs [aria-current]')?.scrollIntoView({ inline: 'center' });
addEventListener('resize', showCurrentTab);
showCurrentTab();
showDraft();
fitText();
scrollToEnd();
markPlace();
