/* The layout's rule: only an explicit Light or Dark sets data-theme; with no
   choice the stylesheet follows the OS. */
(function(){try{var t=localStorage.getItem('seamless-theme');if(t==='dark'||t==='light')document.documentElement.setAttribute('data-theme',t);}catch(e){}})();
