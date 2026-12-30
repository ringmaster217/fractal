// What several steps do in a page.

import { expect, type Page } from '@playwright/test';

export async function signIn(
  page: Page,
  base: string,
  username: string,
  password: string,
): Promise<void> {
  await page.goto(`${base}/sign-in`);
  await page.getByLabel('Username').fill(username);
  await page.getByLabel('Password').fill(password);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await expect(page).not.toHaveURL(/sign-in/);
}

export function position(page: Page): Promise<number> {
  return page.locator('video').evaluate((v: HTMLVideoElement) => v.currentTime);
}

/** Waits for the picture to be moving, past `after` seconds. */
export async function playing(page: Page, after = 0): Promise<void> {
  await expect.poll(() => position(page), { timeout: 30_000 }).toBeGreaterThan(after + 1);
}

export async function seek(page: Page, seconds: number): Promise<void> {
  await page.getByRole('slider', { name: 'Seek' }).fill(String(seconds));
}

export async function stopPlayer(page: Page): Promise<void> {
  await page.getByRole('button', { name: 'Stop', exact: true }).click();
  await expect(page.locator('video')).toHaveCount(0);
}

/** The subtitle lines on screen. */
export function cues(page: Page): Promise<string[]> {
  return page.locator('video').evaluate((v: HTMLVideoElement) =>
    Array.from(v.textTracks)
      .filter((t) => t.mode === 'showing')
      .flatMap((t) => Array.from(t.activeCues ?? [], (c) => (c as VTTCue).text)),
  );
}
