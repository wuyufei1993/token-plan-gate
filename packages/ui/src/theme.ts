const media = window.matchMedia('(prefers-color-scheme: dark)')

export function applySystemTheme() {
  const effective = media.matches ? 'dark' : 'light'
  document.documentElement.dataset.theme = effective
  document.documentElement.style.colorScheme = effective
}

export function watchSystemTheme() {
  applySystemTheme()
  const listener = () => applySystemTheme()
  media.addEventListener('change', listener)
  return () => media.removeEventListener('change', listener)
}