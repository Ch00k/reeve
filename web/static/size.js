// The screen of an agent shows in the font of a pre. This returns how many columns and
// rows of it fit in a box.
const measureScreen = (box) => {
  const screen = document.createElement('pre');
  const text = document.createElement('span');
  text.textContent = '0'.repeat(100);
  screen.append(text);
  screen.style.whiteSpace = 'pre';
  // The scrollbar of a screen that is higher than the box can take some of its width.
  screen.style.height = `${box.clientHeight + 1}px`;
  box.append(screen);
  const style = getComputedStyle(screen);
  const padding = 2 * parseFloat(style.padding);
  const size = {
    // The browser rounds the width of the text up to a fraction of a pixel.
    columns: Math.floor((screen.clientWidth - padding) / text.getBoundingClientRect().width * 100 + 0.01),
    rows: Math.floor((box.clientHeight - padding) / parseFloat(style.lineHeight)),
  };
  screen.remove();
  return size;
};
// The font loads only once something needs it, which a page may not have yet.
document.fonts.load('12px "Iosevka Fixed"');
