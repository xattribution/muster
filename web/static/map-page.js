// The web Map view: fetch the graph and draw it; open an asset on its page.
import { renderMap } from '/static/map.js';
const el = document.getElementById('map');
const r = await fetch('/assets/map.json', { headers: { Accept: 'application/json' } });
if (r.ok) {
  renderMap(el, await r.json(), {
    focus: new URLSearchParams(location.search).get('focus'),
    onOpen: (name) => { location.href = '/assets/by-name/' + encodeURIComponent(name); },
  });
} else {
  el.innerHTML = '<div class="empty">The map could not load.</div>';
}
