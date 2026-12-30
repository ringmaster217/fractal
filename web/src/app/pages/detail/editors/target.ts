/** The movie or episode whose tracks, transcript and markers are edited. */
export interface ItemRef {
  kind: 'movie' | 'episode';
  id: string;
  /** Where its tracks, transcript and markers are: /v1/movies/{id}. */
  path: string;
  /** Where it is queued for work, which for an episode is under its season. */
  jobPath: string;
}
