import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { App } from './app';
import { routes } from './app.routes';

describe('App', () => {
  beforeEach(() => {
    TestBed.configureTestingModule({ providers: [provideRouter(routes)] });
  });

  it('creates', () => {
    const fixture = TestBed.createComponent(App);
    expect(fixture.componentInstance).toBeTruthy();
  });

  for (const url of ['/', '/some/deep/link']) {
    it(`renders the home page at ${url}`, async () => {
      const harness = await RouterTestingHarness.create(url);
      const heading = harness.routeNativeElement?.querySelector('h1');
      expect(heading?.textContent).toBe('Fractal');
    });
  }
});
