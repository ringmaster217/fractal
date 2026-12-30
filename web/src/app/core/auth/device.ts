/** How this browser names itself at sign-in, to tell sessions apart. */
export function device(storage: Storage): { deviceId: string; deviceName: string } {
  const key = 'fractal.device';
  let deviceId = storage.getItem(key);
  if (!deviceId) {
    // Not randomUUID, which needs a secure context.
    const random = crypto.getRandomValues(new Uint8Array(12));
    deviceId = `web-${Array.from(random, (b) => b.toString(16).padStart(2, '0')).join('')}`;
    storage.setItem(key, deviceId);
  }
  return { deviceId, deviceName: describe(navigator.userAgent) };
}

export function describe(userAgent: string): string {
  const match = (table: [RegExp, string][]) => table.find(([p]) => p.test(userAgent))?.[1];
  const browser = match([
    [/Edg\//, 'Edge'],
    [/OPR\//, 'Opera'],
    [/Firefox\//, 'Firefox'],
    [/Chrom(e|ium)\//, 'Chrome'],
    [/Safari\//, 'Safari'],
  ]);
  const system = match([
    [/Android/, 'Android'],
    [/iPhone|iPad/, 'iOS'],
    [/Windows/, 'Windows'],
    [/Mac OS X/, 'macOS'],
    [/Linux/, 'Linux'],
  ]);
  return [browser ?? 'Web browser', system].filter(Boolean).join(' on ');
}
