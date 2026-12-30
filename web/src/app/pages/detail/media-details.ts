import { Component, computed, input, output } from '@angular/core';
import {
  type AudioStream,
  type MediaSource,
  type PlaybackInfo,
  VideoStream_DynamicRange,
} from '@gen/fractal/v1/media_pb';
import { type TranscodeJob, TranscodeJob_State } from '@gen/fractal/v1/transcode_job_pb';

import { formatBitrate, formatBytes, formatDuration, seconds } from '../../shared/format';
import { StateTag } from '../../shared/state-tag';
import { playability } from './playability';

const RANGES: Record<VideoStream_DynamicRange, string> = {
  [VideoStream_DynamicRange.DYNAMIC_RANGE_UNSPECIFIED]: '',
  [VideoStream_DynamicRange.SDR]: 'SDR',
  [VideoStream_DynamicRange.HDR10]: 'HDR10',
  [VideoStream_DynamicRange.HDR10_PLUS]: 'HDR10+',
  [VideoStream_DynamicRange.DOLBY_VISION]: 'Dolby Vision',
  [VideoStream_DynamicRange.HLG]: 'HLG',
};

const languages = new Intl.DisplayNames(['en'], { type: 'language' });

export function languageName(code: string): string {
  if (!code || code === 'und') {
    return 'Unknown language';
  }
  try {
    return languages.of(code) ?? code;
  } catch {
    return code;
  }
}

const channels = (n: number) =>
  n === 1 ? 'mono' : n === 2 ? 'stereo' : n === 6 ? '5.1' : n === 8 ? '7.1' : `${n} channels`;

/** A title's file, the copies made of it, and whether they play. */
@Component({
  selector: 'app-media-details',
  imports: [StateTag],
  host: { class: 'flex flex-col gap-5' },
  template: `
    @if (status(); as current) {
      <div class="card p-3" role="status">
        <p class="flex items-center gap-2 text-xs font-medium">
          <app-state-tag [state]="stateName()" />
          {{ current.note || 'Ready to play.' }}
        </p>
        @if (job(); as last) {
          <p class="mt-1.5 text-[11px] text-muted">
            Last job: {{ jobState(last) }}
            @if (last.state === running) {
              ({{ last.progressPercent }}%)
            }
            @if (last.error) {
              — {{ last.error.message }}
            }
          </p>
        }
      </div>
    }

    @if (source(); as file) {
      <section aria-labelledby="file-heading">
        <h2 id="file-heading" class="group-label mb-2">File</h2>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1 text-xs">
          <dt class="text-muted">Path</dt>
          <dd class="font-mono break-all">{{ file.filePath }}</dd>
          <dt class="text-muted">Size</dt>
          <dd>{{ size() }}</dd>
          @if (video()) {
            <dt class="text-muted">Video</dt>
            <dd>{{ video() }}</dd>
          }
          @for (track of file.audio; track track.streamIndex) {
            <dt class="text-muted">{{ $first ? 'Audio' : '' }}</dt>
            <dd>{{ audio(track) }}</dd>
          }
          @if (file.subtitles.length) {
            <dt class="text-muted">Subtitles</dt>
            <dd>{{ subtitles() }}</dd>
          }
        </dl>
      </section>
    }

    @if (playback()?.videoRenditions?.length || playback()?.audioRenditions?.length) {
      <section aria-labelledby="copies-heading">
        <h2 id="copies-heading" class="group-label mb-2">Transcoded copies</h2>
        <div class="card overflow-x-auto">
          <table class="table">
            <thead>
              <tr>
                <th scope="col">Profile</th>
                <th scope="col">Contents</th>
                <th scope="col">Bitrate</th>
                <th scope="col">Size</th>
                @if (deletable()) {
                  <th scope="col"><span class="sr-only">Actions</span></th>
                }
              </tr>
            </thead>
            <tbody>
              @for (row of copies(); track row.key) {
                <tr>
                  <td>{{ row.profileId }}</td>
                  <td>{{ row.contents }}</td>
                  <td>{{ row.bitrate }}</td>
                  <td>{{ row.size }}</td>
                  @if (deletable()) {
                    <td class="text-right">
                      <button
                        type="button"
                        class="btn btn-ghost"
                        [attr.aria-label]="'Delete the copies made by ' + row.profileId"
                        (click)="deleteProfile.emit(row.profileId)"
                      >
                        Delete
                      </button>
                    </td>
                  }
                </tr>
              }
            </tbody>
          </table>
        </div>
      </section>
    }
  `,
})
export class MediaDetails {
  readonly source = input<MediaSource>();
  readonly playback = input<PlaybackInfo>();
  /** The latest transcode job, for those who may see jobs. */
  readonly job = input<TranscodeJob | null>(null);
  readonly deletable = input(false);
  /** A profile whose copies are to go. */
  readonly deleteProfile = output<string>();

  protected readonly running = TranscodeJob_State.RUNNING;

  protected readonly status = computed(() => playability(this.source(), this.playback()));
  protected readonly stateName = computed(() => {
    const playback = this.playback();
    const names = ['NOT_TRANSCODED', 'NOT_TRANSCODED', 'TRANSCODING', 'PARTIAL', 'READY', 'STALE'];
    return names[playback?.state ?? 0];
  });

  protected readonly size = computed(() => {
    const source = this.source()!;
    return [
      formatBytes(source.sizeBytes),
      formatDuration(seconds(source.duration)),
      source.container,
    ]
      .filter(Boolean)
      .join(' · ');
  });

  protected readonly video = computed(() => {
    const video = this.source()?.video;
    if (!video) {
      return '';
    }
    return [
      video.codec.toUpperCase(),
      `${video.width}×${video.height}`,
      video.frameRate ? `${Math.round(video.frameRate * 1000) / 1000} fps` : '',
      video.bitrateBps ? formatBitrate(video.bitrateBps) : '',
      RANGES[video.dynamicRange],
    ]
      .filter(Boolean)
      .join(' · ');
  });

  protected audio(track: AudioStream): string {
    return [
      languageName(track.languageCode),
      track.title,
      track.codec.toUpperCase(),
      channels(track.channels),
      track.isDefault ? 'default' : '',
    ]
      .filter(Boolean)
      .join(' · ');
  }

  protected readonly subtitles = computed(() =>
    this.source()!
      .subtitles.map((s) => `${languageName(s.languageCode)} (${s.codec})`)
      .join(', '),
  );

  protected readonly copies = computed(() => {
    const playback = this.playback();
    const video = (playback?.videoRenditions ?? []).map((r) => ({
      key: r.profileId,
      profileId: r.profileId,
      contents: [
        r.videoCodec.toUpperCase(),
        `${r.width}×${r.height}`,
        RANGES[r.dynamicRange],
        r.tonemapped ? `tone-mapped from ${RANGES[r.sourceDynamicRange]}` : '',
      ]
        .filter(Boolean)
        .join(' · '),
      bitrate: formatBitrate(r.bitrateBps),
      size: formatBytes(r.sizeBytes),
    }));
    const audio = (playback?.audioRenditions ?? []).map((r) => ({
      key: `${r.profileId}/${r.sourceStreamIndex}`,
      profileId: r.profileId,
      contents: [
        r.displayLabel || languageName(r.languageCode),
        r.codec.toUpperCase(),
        channels(r.channels),
      ].join(' · '),
      bitrate: formatBitrate(r.bitrateBps),
      size: formatBytes(r.sizeBytes),
    }));
    return [...video, ...audio];
  });

  protected jobState(job: TranscodeJob): string {
    return TranscodeJob_State[job.state].toLowerCase();
  }
}
