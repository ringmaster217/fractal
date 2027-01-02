import { MediaPlayer, type MediaInfo } from 'dashjs';

import { type Engine, type EngineEvents, type EngineOptions, type Track } from './engine';
import { forScreen } from './video-set';

/** dash.js error codes that mean the browser cannot decode what there is. */
const CODEC_ERRORS = new Set([
  23, // CAPABILITY_MEDIASOURCE
  32, // MANIFEST_ERROR_ID_NOSTREAMS: every representation was filtered out
  35, // MEDIASOURCE_TYPE_UNSUPPORTED
]);
/** Those that mean the server did not give what was asked. */
const NETWORK_ERRORS = new Set([11, 25, 27, 28]);

export function dashEngine(
  video: HTMLVideoElement,
  events: EngineEvents,
  options: EngineOptions,
): Engine {
  const player = MediaPlayer().create();
  player.updateSettings({
    streaming: {
      // The server's watch state is what remembers choices.
      lastBitrateCachingInfo: { enabled: false },
      lastMediaSettingsCachingInfo: { enabled: false },
      abr: {
        // In kilobits per second.
        maxBitrate: options.maxBitrateBps
          ? { video: Math.floor(options.maxBitrateBps / 1000) }
          : {},
      },
    },
  });

  // Left to itself dash.js takes the most efficient set, HDR or not.
  player.setCustomInitialTrackSelectionFunction((tracks) =>
    forScreen(tracks, window.matchMedia('(dynamic-range: high)').matches),
  );

  player.on(MediaPlayer.events['STREAM_INITIALIZED'], () => events.ready());
  player.on(MediaPlayer.events['ERROR'], (event) => {
    const code = (event as unknown as { error?: { code?: number } }).error?.code ?? 0;
    events.failed(
      CODEC_ERRORS.has(code) ? 'codec' : NETWORK_ERRORS.has(code) ? 'network' : 'other',
    );
  });
  player.on(MediaPlayer.events['PLAYBACK_ERROR'], () => {
    const code = video.error?.code;
    events.failed(
      code === MediaError.MEDIA_ERR_DECODE || code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED
        ? 'codec'
        : code === MediaError.MEDIA_ERR_NETWORK
          ? 'network'
          : 'other',
    );
  });

  const describe = (track: MediaInfo, index: number): Track => {
    const role = (value: string) => !!track.roles?.some((r) => r.value === value);
    return {
      // A subtitle set holds one representation, named by the track's ID; the
      // set's own number changes as tracks come and go.
      id: String((track.type === 'text' && track.bitrateList?.[0]?.id) || (track.id ?? index)),
      lang: track.lang ?? '',
      label: track.labels?.[0]?.text ?? '',
      forced: role('forced-subtitle'),
      hearingImpaired: role('caption'),
    };
  };
  const find = (type: 'audio' | 'text', id: string) =>
    player.getTracksFor(type).find((track, i) => describe(track, i).id === id);

  return {
    load(url, startSeconds) {
      player.initialize(video);
      player.setAutoPlay(true);
      player.attachSource(url, startSeconds || undefined);
    },
    audioTracks: () => player.getTracksFor('audio').map(describe),
    audioTrack() {
      const current = player.getCurrentTrackFor('audio');
      return current ? describe(current, current.index ?? 0).id : '';
    },
    selectAudio(id) {
      const track = find('audio', id);
      if (track) {
        player.setCurrentTrack(track);
      }
    },
    textTracks: () => player.getTracksFor('text').map(describe),
    selectText(id) {
      const track = id === null ? undefined : find('text', id);
      if (track) {
        player.setCurrentTrack(track);
      }
      player.enableText(!!track);
    },
    destroy: () => player.destroy(),
  };
}
