/* Apply a chosen theme, the sidebar state and a folded Knowledge sky before
   first paint, so none of them flashes. Only an explicit Light or Dark sets data-theme: with no choice
   (System) the stylesheet follows the OS through prefers-color-scheme, which
   resolves before paint with no script at all. Both are per-browser
   conveniences, never server state. With no choice stored the sidebar is
   the rail from 721 to 1100px (shell.js's RAIL is the same query). The
   entrance (html.reveal: the page
   settles in and its numbers count up, shell.js) plays on the first page a
   tab shows, never again in that tab, and not at all without storage. */
(function(){var d=document.documentElement;d.classList.add('js');var s=null;try{if(!sessionStorage.getItem('seamless-arrived')){sessionStorage.setItem('seamless-arrived','1');d.classList.add('reveal');}}catch(e){}try{var t=localStorage.getItem('seamless-theme');if(t==='dark'||t==='light')d.setAttribute('data-theme',t);s=localStorage.getItem('seamless-sidebar');if(localStorage.getItem('seamless-sky')==='folded')d.setAttribute('data-sky','folded');}catch(e){}if(s==='collapsed'||(s!=='expanded'&&window.matchMedia&&matchMedia('(min-width: 721px) and (max-width: 1100px)').matches))d.setAttribute('data-sidebar','collapsed');})();
