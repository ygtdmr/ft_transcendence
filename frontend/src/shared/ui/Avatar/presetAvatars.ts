import alien from '@assets/avatars/alien-avatar.svg';
import astronaut from '@assets/avatars/astronaut-avatar.svg';
import aviatorFox from '@assets/avatars/aviator-fox-avatar.svg';
import blondSunglasses from '@assets/avatars/blond-sunglasses-avatar.svg';
import brainRobot from '@assets/avatars/brain-robot-avatar.svg';
import cyborgCat from '@assets/avatars/cyborg-cat-avatar.svg';
import glassesBoy from '@assets/avatars/glasses-boy-avatar.svg';
import headphonesGirl from '@assets/avatars/headphones-girl-avatar.svg';
import orc from '@assets/avatars/orc-avatar.svg';
import punk from '@assets/avatars/punk-avatar.svg';
import scholarOwl from '@assets/avatars/scholar-owl-avatar.svg';

/**
 * The ready-made avatars' artwork, bundled with the app and keyed by preset id.
 *
 * The server stores only the chosen preset's id and names it with the URL
 * `/avatars/presets/{preset_id}.png`. The app draws each preset from its own SVG instead,
 * so the URL serves as the preset's identifier, not as a file to download.
 */
const PRESET_ARTWORK: Readonly<Record<string, string>> = {
  alien,
  astronaut,
  'aviator-fox': aviatorFox,
  'blond-sunglasses': blondSunglasses,
  'brain-robot': brainRobot,
  'cyborg-cat': cyborgCat,
  'glasses-boy': glassesBoy,
  'headphones-girl': headphonesGirl,
  orc,
  punk,
  'scholar-owl': scholarOwl,
};

const PRESET_PATH = /^\/avatars\/presets\/([a-z0-9-]+)\.png$/;

/** The bundled artwork of a preset, or `undefined` for an id this app does not know. */
export function presetArtwork(presetId: string): string | undefined {
  return Object.hasOwn(PRESET_ARTWORK, presetId) ? PRESET_ARTWORK[presetId] : undefined;
}

/**
 * The image to draw for an avatar URL: a known preset's bundled artwork, otherwise the
 * URL itself. The server may prefix its public origin to the path.
 */
export function avatarSource(url: string): string {
  let path: string;
  try {
    path = new URL(url, window.location.origin).pathname;
  } catch {
    return url;
  }
  const id = PRESET_PATH.exec(path)?.[1];
  return (id !== undefined && presetArtwork(id)) || url;
}
