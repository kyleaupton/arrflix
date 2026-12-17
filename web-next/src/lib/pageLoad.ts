// Full page loads, apart from router navigation so tests can stand in for them.
export function reloadPage(): void {
  window.location.reload()
}

export function loadPage(path: string): void {
  window.location.assign(path)
}
