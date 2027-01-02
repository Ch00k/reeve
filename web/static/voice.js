// Records a message, has the server transcribe it, and puts the text into the prompt box
// of live.js. From the start of a recording until its text is there or the recording is
// dropped, the page makes no other request. So the box can't change to another
// conversation or question meanwhile, and no answer can lead to the sign-in page, which
// would lose the recording.
const mic = document.querySelector('#mic');
const voice = document.querySelector('#voice');
const dropButton = voice.querySelector('#drop-recording');
const retryButton = voice.querySelector('#retry-recording');

const recordingLimit = 5 * 60_000;
const countdownLength = 30_000;
// The server waits 2 minutes for a recording and 1 minute for its text.
const answerLimit = 200_000;
const recordingFormat = ['audio/mp4;codecs=mp4a.40.2', 'audio/ogg;codecs=opus']
  .find((type) => window.MediaRecorder?.isTypeSupported(type));

// The recording that the page is busy with. Its stage is asking (for the microphone),
// recording, transcribing or failed. What belongs to one that is no longer here has no
// effect any more.
let recording;
// After a recording, the buttons for the agent wait for a new version of the page.
let isOutdated = false;
// The other requests that are on their way.
const requests = new Set();

const setText = (element, text) => {
  // A screen reader can read a text again that is only set again.
  if (element.textContent !== text) element.textContent = text;
};
const formatTime = (milliseconds) => {
  const seconds = Math.floor(milliseconds / 1000);
  return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
};
const showVoice = () => {
  const stage = recording?.stage;
  const buttons = document.querySelectorAll('.activity button, .keys button, .send button:not(#mic), .start button, #close');
  for (const button of buttons) button.disabled = Boolean(recording) || isOutdated;
  mic.disabled = recording ? stage !== 'recording' : requests.size > 0;
  mic.classList.toggle('on', stage === 'recording');
  mic.ariaLabel = stage === 'recording' ? 'Stop recording' : 'Record a message';

  const wasHidden = voice.hidden;
  voice.hidden = !recording;
  if (recording) {
    const left = recording.startedAt + recordingLimit - Date.now();
    const isEnding = left <= countdownLength;
    setText(voice.querySelector('[role="status"]'), {
      asking: 'Waiting for the microphone',
      recording: isEnding ? 'Recording stops in' : 'Recording',
      transcribing: 'Transcribing',
      failed: recording.failure,
    }[stage]);
    setText(
      voice.querySelector('[role="timer"]'),
      stage === 'recording' ? formatTime(isEnding ? Math.max(left, 0) : recordingLimit - left) : '',
    );
    setText(dropButton, stage === 'failed' ? 'Discard' : 'Cancel');
    retryButton.hidden = stage !== 'failed';
  }
  if (voice.hidden !== wasHidden || stage === 'failed') keepPlace();
};

const releaseMicrophone = ({ stream }) => stream?.getTracks().forEach((track) => track.stop());
const finishRecording = (note) => {
  const finished = recording;
  recording = undefined;
  clearInterval(finished.timer);
  finished.request?.abort();
  if (finished.recorder?.state === 'recording') finished.recorder.stop();
  releaseMicrophone(finished);

  isOutdated = true;
  showVoice();
  if (note) {
    showNote(note);
    keepPlace();
  }
  // A new version of the page would wait until no text of it is selected.
  if (getSelection().containsNode(live, true)) getSelection().removeAllRanges();
  live.dispatchEvent(new Event('update'));
};

const insertText = (text) => {
  // Another tab can have changed or sent the draft.
  const draft = localStorage.getItem(shown.draft) ?? '';
  if (elements.text.value !== draft) elements.text.value = draft;
  const { value, selectionStart, selectionEnd } = elements.text;
  const before = /[^\s([{]$/.test(value.slice(0, selectionStart)) ? ' ' : '';
  const after = /^[^\s.,;:!?)\]}]/.test(value.slice(selectionEnd)) ? ' ' : '';
  elements.text.setRangeText(before + text + after, selectionStart, selectionEnd, 'end');
  // The page keeps it as it keeps a typed text.
  elements.text.dispatchEvent(new Event('input'));
};

// iOS ends the requests of a page that is hidden.
const untilVisible = () => new Promise((resolve) => {
  const check = () => {
    if (document.hidden) return;
    document.removeEventListener('visibilitychange', check);
    resolve();
  };
  document.addEventListener('visibilitychange', check);
  check();
});
const requestText = async ({ sound, request }) => {
  const late = setTimeout(() => request.abort(), answerLimit);
  try {
    const response = await fetch(`${mic.dataset.address}?process=${elements.process.value}`, {
      method: 'POST',
      headers: { 'Content-Type': sound.type },
      body: sound,
      redirect: 'manual',
      signal: request.signal,
    });
    // The server redirects to the sign-in page.
    if (response.type === 'opaqueredirect') {
      return { failure: 'Your sign-in has expired. Sign in again in another tab, then try again here.' };
    }
    const result = await response.json().catch(() => undefined);
    if (response.ok && typeof result?.text === 'string') return { text: result.text };
    return { failure: result?.error ?? `The server did not transcribe the recording (status ${response.status}).` };
  } catch {
    return { failure: 'No answer from the server.' };
  } finally {
    clearTimeout(late);
  }
};
const transcribe = async (current) => {
  current.stage = 'transcribing';
  showVoice();
  await untilVisible();
  if (recording !== current) return;
  if (!current.sound.size) {
    finishRecording('The microphone gave no sound. Check it, then record again.');
    return;
  }

  current.request = new AbortController();
  const { text, failure } = await requestText(current);
  if (recording !== current) return;
  if (failure) {
    Object.assign(current, { stage: 'failed', failure });
    showVoice();
  } else if (text) {
    insertText(text);
    finishRecording(current.note);
  } else finishRecording('No speech was recognised. Check the microphone, then record again.');
};

// All that was recorded until here is transcribed. The note tells why it ended if the user
// did not end it.
const endRecording = (current, note) => {
  if (recording !== current || current.stage !== 'recording') return;
  current.stage = 'transcribing';
  current.note = note;
  clearInterval(current.timer);
  showVoice();
  if (current.recorder.state !== 'inactive') current.recorder.stop();
};
const interrupted = 'The recording was interrupted. Check the end of the text.';
const describeMicrophoneError = ({ name }) => ({
  NotAllowedError: 'The microphone is blocked. Allow it for this site in the settings of your browser, then reload this '
    + 'page. On an iPhone, it is under Settings > Apps > Safari > Microphone.',
  NotFoundError: 'No microphone was found.',
  NotReadableError: 'The microphone can\'t be used now. Close other apps that use it, then try again.',
}[name] ?? `This browser could not record (${name}).`);
const startRecording = async () => {
  const current = { stage: 'asking' };
  recording = current;
  live.dispatchEvent(new Event('htmx:abort'));
  answer.replaceChildren();
  showVoice();
  try {
    current.stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    if (recording !== current) {
      releaseMicrophone(current);
      return;
    }

    const recorder = new MediaRecorder(current.stream, { mimeType: recordingFormat, audioBitsPerSecond: 64_000 });
    const parts = [];
    recorder.addEventListener('dataavailable', ({ data }) => parts.push(data));
    // It also stops by itself once the microphone has ended.
    recorder.addEventListener('stop', () => {
      releaseMicrophone(current);
      endRecording(current, interrupted);
      if (recording !== current) return;
      current.sound = new Blob(parts, { type: recordingFormat });
      transcribe(current);
    });
    for (const track of current.stream.getTracks()) {
      // Firefox runs no listeners that addEventListener adds to a track.
      track.onmute = () => endRecording(current, interrupted);
      track.onended = track.onmute;
    }
    recorder.start();
    current.recorder = recorder;
  } catch (error) {
    releaseMicrophone(current);
    if (recording === current) finishRecording(describeMicrophoneError(error));
    return;
  }

  current.stage = 'recording';
  // A hidden page runs its timers late, so the clock counts.
  current.startedAt = Date.now();
  current.timer = setInterval(() => {
    if (Date.now() - current.startedAt < recordingLimit) showVoice();
    else endRecording(current, `The recording stopped after ${formatTime(recordingLimit)} minutes. Record again to add more.`);
  }, 200);
  showVoice();
  if (document.hidden) endRecording(current, interrupted);
};

mic.addEventListener('click', () => {
  if (recording) endRecording(recording);
  else startRecording();
});
dropButton.addEventListener('click', () => finishRecording());
retryButton.addEventListener('click', () => transcribe(recording));
document.addEventListener('visibilitychange', () => {
  if (document.hidden && recording) endRecording(recording, interrupted);
});

document.addEventListener('htmx:before:request', (event) => {
  if (recording) event.preventDefault();
  if (event.target !== live) requests.add(event.detail.ctx);
  showVoice();
}, true);
document.addEventListener('htmx:finally:request', ({ target, detail }) => {
  requests.delete(detail.ctx);
  // The page shows the current version already.
  if (target === live && detail.ctx.response?.status === 204) isOutdated = false;
  showVoice();
});
document.addEventListener('htmx:after:swap', ({ target, detail }) => {
  // It also comes after an error, which changes nothing on the page.
  if (target === live && detail.ctx.response.status === 200) isOutdated = false;
  showVoice();
});

const wouldLose = () => Boolean(recording?.startedAt);
addEventListener('beforeunload', (event) => {
  if (wouldLose()) event.preventDefault();
});
// iOS can skip that event, so the links of this page ask too.
document.addEventListener('click', (event) => {
  const link = event.target.closest('a[href]');
  if (!link || link.target || event.ctrlKey || event.metaKey || event.shiftKey || !wouldLose()) return;
  if (confirm('Discard the recording and leave this page?')) finishRecording();
  else event.preventDefault();
}, true);

mic.hidden = !recordingFormat || !navigator.mediaDevices?.getUserMedia;
