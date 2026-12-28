export function formatShortPath(fullPath: string): string {
  const normalized = fullPath.trim();
  if (!normalized) return '';
  const homeMatch = normalized.match(/^\/(?:Users|home)\/[^/]+(\/.*)?$/);
  if (homeMatch) {
    return `~${homeMatch[1] ?? ''}`;
  }
  return normalized;
}

export function pathBasename(fullPath: string): string {
  const trimmed = fullPath.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  if (trimmed === '~' || trimmed === '/') return trimmed;
  const idx = trimmed.lastIndexOf('/');
  return idx >= 0 ? trimmed.slice(idx + 1) : trimmed;
}
