// Signs in with a passkey, or creates one. Browsers ask for a passkey only after a
// tap, so both start with the button.
const button = document.querySelector('button');
const note = document.querySelector('[role="status"]');
const isCreating = button.id === 'create';

// The secret of the link that leads here is behind its #, which stays in the browser.
// It goes from the address, and so from the history.
const token = location.hash.slice(1);
if (token) history.replaceState(null, '', location.pathname);
// Another link, opened in the same tab, changes only what is behind the #.
addEventListener('hashchange', () => location.reload());

class Refusal extends Error {}
const post = async (path, body) => {
  const response = await fetch(path, { method: 'POST', body, signal: AbortSignal.timeout(10_000) });
  if (response.ok) return response;
  throw new Refusal(response.status < 500 ? await response.text() : 'The server has a problem. Try again later.');
};
const readOptions = async (path, body) => (await (await post(path, body)).json()).publicKey;

// What comes after an enrolment is the sign-in.
const finish = (text) => {
  const next = document.querySelector('a');
  note.textContent = text;
  button.hidden = true;
  next.hidden = false;
  next.focus();
};
const create = async () => {
  const publicKey = PublicKeyCredential.parseCreationOptionsFromJSON(await readOptions('/enroll/options', token));
  await post('/enroll', JSON.stringify(await navigator.credentials.create({ publicKey })));
  finish('Passkey created.');
};
const signIn = async () => {
  const publicKey = PublicKeyCredential.parseRequestOptionsFromJSON(await readOptions('/sign-in/options'));
  await post('/sign-in', JSON.stringify(await navigator.credentials.get({ publicKey })));
  location.replace(button.dataset.next);
};

const showError = (error) => {
  if (error instanceof Refusal) note.textContent = error.message;
  else if (error.name === 'InvalidStateError' && isCreating) finish('This device already has a passkey for this site.');
  else if (error.name === 'NotAllowedError') note.textContent = `No passkey was ${isCreating ? 'created' : 'used'}. Try again.`;
  else if (['TypeError', 'TimeoutError'].includes(error.name)) note.textContent = 'No answer from the server. Try again.';
  else note.textContent = `This browser could not use a passkey (${error.name}).`;
};
button.addEventListener('click', async () => {
  if (button.ariaBusy) return;
  button.ariaBusy = 'true';
  note.textContent = '';
  try {
    await (isCreating ? create() : signIn());
  } catch (error) {
    showError(error);
  }
  button.ariaBusy = null;
});

const stop = (text) => {
  note.textContent = text;
  button.hidden = true;
};
if (!window.PublicKeyCredential?.parseRequestOptionsFromJSON) stop('This browser can\'t use passkeys. Update it, or open this page in another one.');
else if (isCreating && !token) stop('Part of this link is missing. Open the whole link again.');
