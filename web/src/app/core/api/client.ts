import { inject, Injectable } from '@angular/core';
import {
  create,
  type DescMessage,
  type JsonValue,
  type MessageInitShape,
  type MessageShape,
  toJson,
} from '@bufbuild/protobuf';

import { Tokens } from '../auth/tokens';
import { decode } from './decode';
import { apiError, ApiError, unreachable } from './errors';
import { FETCH } from './fetch';

export type Query = Record<string, string | number | boolean | undefined>;

export interface RequestOptions {
  query?: Query;
  signal?: AbortSignal;
  /** False for the methods that take no token. */
  auth?: boolean;
  /** A token to send as it is, with no refresh: for signing out. */
  token?: string;
  /** Let the request finish though the page is going away. */
  keepalive?: boolean;
  /** Further headers, such as Range. */
  headers?: Record<string, string>;
}

/** A request body and the message type it is encoded as. */
export interface Body<D extends DescMessage> {
  schema: D;
  value: MessageInitShape<D>;
}

/** The /v1 API, typed by the generated messages. */
@Injectable({ providedIn: 'root' })
export class ApiClient {
  private readonly fetch = inject(FETCH);
  private readonly tokens = inject(Tokens);

  get<R extends DescMessage>(
    response: R,
    path: string,
    options?: RequestOptions,
  ): Promise<MessageShape<R>> {
    return this.call(response, 'GET', path, undefined, options);
  }

  post<R extends DescMessage, Q extends DescMessage>(
    response: R,
    path: string,
    body?: Body<Q>,
    options?: RequestOptions,
  ): Promise<MessageShape<R>> {
    return this.call(response, 'POST', path, body && encode(body), options);
  }

  /** Changes the fields of a resource that updateMask names. */
  patch<D extends DescMessage>(
    schema: D,
    path: string,
    value: MessageInitShape<D>,
    updateMask: string[],
    options?: RequestOptions,
  ): Promise<MessageShape<D>> {
    return this.call(schema, 'PATCH', path, encode({ schema, value }), {
      ...options,
      query: { ...options?.query, updateMask: updateMask.join(',') },
    });
  }

  /** Sends a form that may hold files, as multipart/form-data. */
  upload<R extends DescMessage>(
    response: R,
    path: string,
    form: FormData,
    options?: RequestOptions,
  ): Promise<MessageShape<R>> {
    return this.call(response, 'POST', path, form, options);
  }

  /** A response that is not a message, such as an image. */
  raw(path: string, options?: RequestOptions): Promise<Response> {
    return this.send('GET', path, undefined, options);
  }

  async delete(path: string, options?: RequestOptions): Promise<void> {
    await this.send('DELETE', path, undefined, options);
  }

  private async call<R extends DescMessage>(
    schema: R,
    method: string,
    path: string,
    body: string | FormData | undefined,
    options?: RequestOptions,
  ): Promise<MessageShape<R>> {
    const response = await this.send(method, path, body, options);
    const json = (await response.json()) as JsonValue;
    return decode(schema, json);
  }

  /**
   * Sends a request with the user's token, refreshing it and trying once more
   * if the server no longer accepts it.
   */
  private async send(
    method: string,
    path: string,
    body: string | FormData | undefined,
    options: RequestOptions = {},
  ): Promise<Response> {
    const url = withQuery(path, options.query);
    const attempt = async (token: string | null): Promise<Response> => {
      const headers = new Headers(options.headers);
      if (token) {
        headers.set('Authorization', `Bearer ${token}`);
      }
      // The browser names a form's type itself, with its boundary.
      if (typeof body === 'string') {
        headers.set('Content-Type', 'application/json');
      }
      try {
        const { signal, keepalive } = options;
        return await this.fetch(url, { method, headers, body, signal, keepalive });
      } catch (error) {
        if (options.signal?.aborted) {
          throw error;
        }
        throw unreachable();
      }
    };

    let token: string | null = null;
    if (options.auth !== false && !options.token) {
      token = await this.tokens.accessToken();
      if (!token) {
        throw new ApiError(401, 'UNAUTHENTICATED', 'You have been signed out.');
      }
    }
    let response = await attempt(options.token ?? token);
    if (response.status === 401 && token) {
      const next = await this.tokens.refresh(token);
      if (next) {
        response = await attempt(next);
      }
    }
    if (!response.ok) {
      throw await apiError(response);
    }
    return response;
  }
}

function encode<D extends DescMessage>({ schema, value }: Body<D>): string {
  return JSON.stringify(toJson(schema, create(schema, value)));
}

/** Escapes the parts of a path that come from data: url`/v1/users/${id}`. */
export function url(strings: TemplateStringsArray, ...parts: (string | number)[]): string {
  return strings.reduce(
    (out, text, i) => out + text + (i < parts.length ? encodeURIComponent(parts[i]) : ''),
    '',
  );
}

function withQuery(path: string, query?: Query): string {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(query ?? {})) {
    if (value !== undefined && value !== '') {
      params.set(name, String(value));
    }
  }
  const encoded = params.toString();
  return encoded ? `${path}?${encoded}` : path;
}
