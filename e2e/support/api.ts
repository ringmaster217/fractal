// The API, for the steps of a test that are not what it is about.

export interface Api {
  get: <T = Record<string, unknown>>(path: string) => Promise<T>;
  post: <T = Record<string, unknown>>(path: string, body?: unknown) => Promise<T>;
  /** The status a request is answered with. */
  status: (method: string, path: string, body?: unknown) => Promise<number>;
}

export async function signedIn(base: string, username: string, password: string): Promise<Api> {
  let token = '';
  const send = (method: string, path: string, body?: unknown) =>
    fetch(base + path, {
      method,
      headers: {
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
        ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  const json = async <T>(method: string, path: string, body?: unknown): Promise<T> => {
    const res = await send(method, path, body);
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
    return (await res.json()) as T;
  };
  ({ accessToken: token } = await json<{ accessToken: string }>('POST', '/v1/auth:signIn', {
    username,
    password,
    deviceName: 'end-to-end tests',
  }));
  return {
    get: (path) => json('GET', path),
    post: (path, body = {}) => json('POST', path, body),
    status: async (method, path, body) => (await send(method, path, body)).status,
  };
}
