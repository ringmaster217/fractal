/** A field the server objected to (spec section 2.16). */
export interface FieldViolation {
  field: string;
  description: string;
}

/** A request the server refused, or could not be asked. */
export class ApiError extends Error {
  constructor(
    /** The HTTP status; 0 if the server could not be reached. */
    readonly httpStatus: number,
    /** The status name, such as NOT_FOUND. */
    readonly status: string,
    message: string,
    readonly details: Record<string, unknown>[] = [],
  ) {
    super(message);
    this.name = 'ApiError';
  }

  get violations(): FieldViolation[] {
    return this.details.flatMap(
      (d) => (d['fieldViolations'] as FieldViolation[] | undefined) ?? [],
    );
  }

  /**
   * What is wrong with the field named, matching the end of the server's field
   * path, so that "path" finds "storageLocation.path".
   */
  violation(field: string): string | undefined {
    return this.violations.find((v) => v.field === field || v.field.endsWith(`.${field}`))
      ?.description;
  }
}

/** What to show a user for any failure. */
export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    return error.message;
  }
  return 'Something went wrong. Try again.';
}

export async function apiError(response: Response): Promise<ApiError> {
  try {
    const body = (await response.json()) as {
      error?: { message?: string; status?: string; details?: Record<string, unknown>[] };
    };
    if (body.error) {
      return new ApiError(
        response.status,
        body.error.status ?? 'UNKNOWN',
        body.error.message ?? response.statusText,
        body.error.details ?? [],
      );
    }
  } catch {
    // Not from the API: a proxy, say.
  }
  return new ApiError(
    response.status,
    'UNKNOWN',
    `The server answered with status ${response.status}.`,
  );
}

export function unreachable(): ApiError {
  return new ApiError(0, 'UNAVAILABLE', "Can't reach the server.");
}
