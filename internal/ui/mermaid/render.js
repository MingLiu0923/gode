// Each diagram runs in an isolated, untrusted local WebView. No source in
// the URL, generated HTML or network requests. Only the latest edit wins.
(() => {
  const stage = document.getElementById('stage');
  const scratch = document.getElementById('scratch');
  const message = document.getElementById('message');
  let revision = 0;
  let zoom = 1;
  let current;

  function fit() {
    if (!current) return;
    const {svg, width, height} = current;
    const scale = Math.min(1, Math.max(1, window.innerWidth - 24) / width) * zoom;
    svg.style.maxWidth = 'none';
    svg.style.width = (width * scale) + 'px';
    svg.style.height = (height * scale) + 'px';
  }
  window.addEventListener('resize', fit);
  window.zoomDiagram = value => {
    zoom = value === 0 ? 1 : Math.min(12, Math.max(0.25, zoom * value));
    fit();
  };
  new ResizeObserver(() => {
    const height = Math.ceil(document.body.getBoundingClientRect().height);
    document.title = 'diagram-height-' + height;
  }).observe(document.body);

  window.drawDiagram = async request => {
    if (request.revision <= revision) return;
    revision = request.revision;
    document.body.classList.toggle('dark', request.dark);
    try {
      mermaid.initialize({
        startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true,
        theme: request.dark ? 'dark' : 'default',
        fontFamily: 'system-ui, sans-serif',
        secure: ['secure', 'securityLevel', 'startOnLoad', 'maxTextSize', 'maxEdges', 'suppressErrorRendering', 'themeCSS']
      });
      const {svg} = await mermaid.render('godeDiagram' + request.revision, request.source, scratch);
      if (revision !== request.revision) return;
      const template = document.createElement('template');
      template.innerHTML = svg;
      const root = template.content.querySelector('svg');
      if (!root) throw new Error('Missing SVG');
      root.querySelectorAll('script,iframe,object,embed,form,link,meta').forEach(el => el.remove());
      root.querySelectorAll('a').forEach(a => {
        a.removeAttribute('href');
        a.removeAttribute('xlink:href');
      });
      const box = root.viewBox.baseVal;
      current = {svg: root, width: box.width || 700, height: box.height || 350};
      stage.replaceChildren(root);
      message.textContent = '';
      fit();
    } catch (error) {
      if (revision !== request.revision) return;
      current = null;
      stage.replaceChildren();
      message.textContent = String(error.message || error).slice(0, 1500);
    } finally {
      if (revision === request.revision) scratch.replaceChildren();
    }
  };
})();
