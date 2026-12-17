// noVNC 1.7.0 build transformations. The complete MPL-covered source is
// distributed as an unmodified npm tarball plus these reproducible edits.
const fs = require('node:fs');
function replace(file, old, replacement) {
  const src = fs.readFileSync(file, 'utf8');
  if (src.split(old).length !== 2) throw new Error('Unexpected upstream input: ' + file);
  fs.writeFileSync(file, src.replace(old, replacement));
}

// Skip the asynchronous H.264 codec probe. Ship a classic defer-compatible
// script without top-level await. Tight/ZRLE/Raw are negotiated normally.
replace('novnc/core/util/browser.js',
  'supportsWebCodecsH264Decode = await _checkWebCodecsH264DecodeSupport();',
  'supportsWebCodecsH264Decode = false;');

// When focus goes to a control in the same page, release pressed modifiers,
// just as the unmodified keyboard already does when the whole window blurs.
for (const method of ['addEventListener', 'removeEventListener']) {
  const line = "window." + method + "('blur', this._eventHandlers.blur);";
  replace('novnc/core/input/keyboard.js', line, line + '\n        this._target.' + method + "('blur', this._eventHandlers.blur);");
}
