// Guards against open redirects (//evil.com, https://evil.com, javascript:).

function isValidRedirect(url: string): boolean {
  if (!url.startsWith("/")) {
    return false;
  }

  if (url.startsWith("//")) {
    return false;
  }

  // Catches "/\evil.com" and "/ /evil.com".
  if (url.includes("://") || url.includes("\\")) {
    return false;
  }

  return true;
}

export function getSafeRedirect(url: string, fallbackUrl: string = "/"): string {
  return isValidRedirect(url) ? url : fallbackUrl;
}
