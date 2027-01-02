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
// conversation is known, that text moves to the end of its draft. An answer is not a
// prompt, so each question has a draft of its own. What is left of these goes to the
// prompt once the agent no longer waits, which can be a while after the question went.
const live = document.querySelector('.live');
const answer = document.querySelector('#answer');
const send = document.querySelector('#send');
const { elements } = send;
const draftName = (process, conversation) => `draft-${conversation || process}`;
const answerName = (process, conversation, question = '') => `answer-${conversation || process}-${question}`;
const answerDrafts = (process, conversation) => {
  const starts = [answerName(process), answerName(process, conversation)];
  return Object.keys(localStorage).filter((key) => starts.some((start) => key.startsWith(start)));
};
let shown = {};
const keepDraft = () => {
  if (elements.text.value) localStorage.setItem(shown.draft, elements.text.value);
  else localStorage.removeItem(shown.draft);
};
const moveDraft = (from, to) => {
  const text = localStorage.getItem(from);
  if (!text) return;
  localStorage.setItem(to, [localStorage.getItem(to), text].filter(Boolean).join('\n'));
  localStorage.removeItem(from);
};
// A text on its way belongs to the conversation that it was sent to, so another
// one waits until the answer is there.
let sending = false;
// A button that was offered for one conversation is not for another.
const dropOffer = () => answer.querySelector('p')?.removeAttribute('data-pastes-anyway');
const showDraft = () => {
  if (!elements.process) return;
  const process = elements.process.value;
  const conversation = elements.conversation.value;
  const question = elements.question?.value;
  const prompt = draftName(process, conversation);
  const draft = question ? answerName(process, conversation, question) : prompt;
  const left = () => (live.querySelector('#waits, [data-may-wait]') ? [] : answerDrafts(process, conversation));
  if (draft === shown.draft && !left().length) return;

  dropOffer();
  if (sending) return;
  if (conversation) {
    moveDraft(draftName(process), prompt);
    const early = answerName(process);
    answerDrafts(process).forEach((name) => moveDraft(name, answerName(process, conversation, name.slice(early.length))));
  }
  left().forEach((name) => moveDraft(name, prompt));
  const text = localStorage.getItem(draft) ?? '';
  if (elements.text.value !== text) elements.text.value = text;
  elements.text.placeholder = question ? 'Type your answer' : 'Message the agent';
  elements.text.ariaLabel = question ? 'Your answer' : 'Message to the agent';
  shown = { conversation, draft };
};
const dropDraft = (sent) => {
  // It can have changed since, also in another tab.
  if (localStorage.getItem(shown.draft) === sent) localStorage.removeItem(shown.draft);
  elements.text.value = localStorage.getItem(shown.draft) ?? '';
};

const showNote = (text) => {
  const note = document.createElement('p');
  note.className = 'note';
  note.textContent = text;
  answer.replaceChildren(note);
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
send.addEventListener('htmx:before:request', () => { sending = true; });
send.addEventListener('htmx:finally:request', () => {
  sending = false;
  showDraft();
  fitText();
});
// Another tab can change or send the same draft. That of a process also goes when
// its conversation is known, so its text stays until this tab knows it too.
addEventListener('storage', ({ key }) => {
  if (!shown.conversation || key !== shown.draft) return;
  elements.text.value = localStorage.getItem(key) ?? '';
  fitText();
});

// Whether the pane still has the agent and the conversation of an action, which may
// not have known the conversation yet.
const isShown = (process, conversation) => live.querySelector('#process')?.value === process
  && ['', live.querySelector('#conversation').value].includes(conversation);

// The server can take a few seconds to see that the agent works on a prompt. Until
// then, the page says so, as Stop is there too.
const activity = document.querySelector('.activity');
const unseenLimit = 4000;
const nothingSent = { at: -Infinity };
let sent = nothingSent;
const hasDialog = () => Boolean(live.querySelector('#waits, #cancels'));
const showActivity = () => {
  const text = live.querySelector('#activity')?.value;
  const wasSent = performance.now() - sent.at < unseenLimit
    && isShown(sent.process, sent.conversation)
    && !hasDialog();
  activity.classList.toggle('sent', wasSent);
  const shownText = activity.querySelector('.working + span');
  const next = text ?? (wasSent ? 'Working' : '');
  // Setting a text again would clear its selection.
  if (shownText.textContent !== next) shownText.textContent = next;
};
// A dialog, or another agent or conversation, ends this for good. A conversation that
// was not known yet can become known only once.
const followSent = () => {
  if (sent === nothingSent) return;
  if (hasDialog() || !isShown(sent.process, sent.conversation)) sent = nothingSent;
  else sent.conversation ||= live.querySelector('#conversation').value;
};
const showSent = (process, conversation) => {
  sent = { at: performance.now(), process, conversation };
  showActivity();
  setTimeout(() => {
    showActivity();
    keepPlace();
  }, unseenLimit);
};

const showView = (query) => {
  live.setAttribute('hx-get', live.getAttribute('hx-get').split('?')[0] + query);
  history.replaceState(null, '', location.pathname + query);
  live.dispatchEvent(new Event('update'));
};

// The second tap of a double tap can fall on a dialog that has just replaced the one
// it was for, or on another button, which takes the place of Enter. So Enter waits
// until what it acts on has shown for a moment, and the others after the prompt box
// comes, goes or becomes that for an answer, a question opens or collapses, or Cancel
// comes or goes.
const enter = document.querySelector('.enter');
const readFacts = () => ({
  digest: live.querySelector('#digest')?.value,
  box: [
    Boolean(live.querySelector('#waits')),
    Boolean(live.querySelector('[data-collapsed]')),
    Boolean(live.querySelector('#cancels')),
    elements.question?.value,
  ].join(),
});
let facts = readFacts();
let [enterSince, boxSince] = [performance.now(), 0];
const markChanges = () => {
  const now = readFacts();
  if (now.digest !== facts.digest) enterSince = performance.now();
  if (now.box !== facts.box) boxSince = performance.now();
  facts = now;
};
const refuseEarly = (event, since, text) => {
  if (performance.now() - since > 500) return;
  event.preventDefault();
  showNote(text);
  atEnd = true;
  keepPlace();
};
// A press that lasts can begin on one dialog and end on the next, and a key that is
// held down repeats.
let pressed;
enter.addEventListener('pointerdown', () => { pressed = facts.digest; });
enter.addEventListener('keydown', (event) => {
  if (!['Enter', ' '].includes(event.key)) return;
  if (!event.repeat) pressed = facts.digest;
  else if (event.key === 'Enter') event.preventDefault();
});
enter.addEventListener('htmx:before:request', (event) => {
  const hasChanged = pressed !== undefined && pressed !== facts.digest;
  pressed = undefined;
  if (elements.question && elements.text.value.trim()) {
    event.preventDefault();
    showNote('Enter was not pressed, as your answer is not in the question yet. Insert it first, or clear the box.');
    keepPlace();
    return;
  }
  refuseEarly(
    event,
    hasChanged ? performance.now() : enterSince,
    'Enter was not pressed, as the screen has only just changed. Check it, then press Enter again.',
  );
});
// The next dialog can look the same. Like all dialogs, it is at the end of the screen,
// where a reader who has scrolled up would not see it.
enter.addEventListener('htmx:after:request', () => {
  enterSince = performance.now();
  atEnd = true;
});
for (const buttons of document.querySelectorAll('.send, .open, [hx-post$="/stop"]')) {
  buttons.addEventListener('htmx:before:request', (event) => refuseEarly(
    event,
    boxSince,
    'Nothing was done, as the screen has only just changed. Check it, then try again.',
  ));
}

// The question before an agent is closed. While it is open, it follows what the
// agent does, and it goes once the pane has another agent or conversation.
const closing = document.querySelector('#closing');
const asked = closing.querySelector('div');
const askToClose = () => {
  const question = live.querySelector('#question');
  // A button that is replaced while it is pressed gets no click.
  if (question.innerHTML !== asked.innerHTML) asked.replaceChildren(...question.cloneNode(true).childNodes);
};
document.addEventListener('click', ({ target }) => {
  if (target.closest('#close')) {
    askToClose();
    closing.showModal();
  } else if (target === closing || target.closest('#closing [type="button"]')) closing.close();
});
// The draft waits as for a text on its way.
closing.addEventListener('htmx:before:request', () => {
  sending = true;
  closing.close();
  showNote('Closing the agent.');
  keepPlace();
});
closing.addEventListener('htmx:finally:request', () => {
  sending = false;
  showDraft();
  fitText();
});
const followAgent = () => {
  if (!closing.open) return;
  const field = (name) => asked.querySelector(`[name="${name}"]`).value;
  if (isShown(field('process'), field('conversation'))) askToClose();
  else closing.close();
};
const dropClosed = (process, conversation) => {
  const drafts = [
    draftName(process),
    draftName(process, conversation),
    ...answerDrafts(process, conversation),
  ];
  drafts.forEach((draft) => localStorage.removeItem(draft));
  if (drafts.includes(shown.draft)) elements.text.value = '';
};

const readCurrentTab = () => document.querySelector('.tabs [aria-current]');
const showCurrentTab = () => readCurrentTab()?.scrollIntoView({ inline: 'center' });
// An agent that starts or stops waiting or working changes the width of its tab, which
// moves those after it. The current tab stays in sight, unless the user has scrolled
// away from it. Without tabs, as when tmux doesn't answer, it counts as in sight, so
// that it is when they return.
const isCurrentTabInSight = () => {
  const tab = readCurrentTab();
  if (!tab) return true;
  const place = tab.getBoundingClientRect();
  const strip = tab.parentElement.getBoundingClientRect();
  // Scrolling can leave a tab a fraction of a pixel outside.
  return place.left >= strip.left - 1 && place.right <= strip.right + 1;
};
let wasCurrentTabInSight = false;
document.addEventListener('htmx:before:swap', () => { wasCurrentTabInSight = isCurrentTabInSight(); });
const keepCurrentTab = () => {
  if (wasCurrentTabInSight && !isCurrentTabInSight()) readCurrentTab()?.scrollIntoView({ inline: 'nearest' });
};
addEventListener('resize', showCurrentTab);

document.addEventListener('htmx:after:swap', ({ target, detail }) => {
  if (target === live) {
    keepCurrentTab();
    markChanges();
    followSent();
    showActivity();
    showDraft();
    followAgent();
  } else {
    const { action, body } = detail.ctx.request;
    if (draftName(body.get('process'), body.get('conversation')) !== shown.draft) dropOffer();
    if (answer.querySelector('[data-arrived]')) dropDraft(body.get('text'));
    if (answer.querySelector('[data-sent]')) showSent(body.get('process'), body.get('conversation'));
    if (answer.querySelector('[data-closed]')) dropClosed(body.get('process'), body.get('conversation'));
    if (answer.querySelector('[data-shows-screen]')) {
      if (action.endsWith('/stop')) {
        sent = nothingSent;
        showActivity();
      }
      showView('?view=screen');
    }
    if (answer.querySelector('[data-started], [data-closed]')) showView('');
  }
  fitText();
});

const showFailure = ({ target }, failed) => {
  if (target === live) showOffline(failed);
  else if (failed) {
    showNote('No answer from the server. Check the screen before you try again.');
    keepPlace();
  }
};
document.addEventListener('htmx:error', (event) => showFailure(event, true));
document.addEventListener('htmx:after:request', (event) => showFailure(event, event.detail.ctx.response.status >= 400));

// The page shows before its fonts, which have other widths.
document.fonts.addEventListener('loadingdone', () => {
  showCurrentTab();
  fitText();
});

showCurrentTab();
showActivity();
showDraft();
fitText();
scrollToEnd();
markPlace();
