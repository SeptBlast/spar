// Apply the saved theme before first paint so dark mode does not flash white.
// A separate classic script: the build's CSP refuses inline scripts.
try {
  var t = (JSON.parse(localStorage.getItem('spar.workspace.v1') || '{}') || {}).theme
  if (t === 'dark' || (t !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches))
    document.documentElement.classList.add('dark')
} catch {
  // Unreadable saved state: keep the default theme.
}
