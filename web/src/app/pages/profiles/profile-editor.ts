import { Component, computed, effect, inject, input, signal, untracked } from '@angular/core';
import { Router, RouterLink } from '@angular/router';
import { create } from '@bufbuild/protobuf';
import {
  type TranscodeCapabilities,
  TranscodeCapabilitiesSchema,
} from '@gen/fractal/v1/capabilities_pb';
import {
  HardwareAccelerationSettings_Backend as Backend,
  HardwareAccelerationSettings_Mode as HardwareMode,
  VideoEncodeSpec_Codec as VideoCodec,
} from '@gen/fractal/v1/encoding_pb';
import {
  AudioTrackSelection_Mode as TrackMode,
  type TranscodeProfile,
  TranscodeProfile_DynamicRangeHandling as Dynamic,
  TranscodeProfile_Kind as Kind,
  TranscodeProfileSchema,
} from '@gen/fractal/v1/transcode_profile_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient, url } from '../../core/api/client';
import { ApiError, errorMessage } from '../../core/api/errors';
import { Auth } from '../../core/auth/auth';
import { Toasts } from '../../shared/toasts';
import { Toggle } from '../../shared/toggle';
import { Loaded } from '../detail/resource';
import { backendName, readLabels } from '../workers/worker-data';
import {
  AUDIO_CODECS,
  changes,
  type Draft,
  draftOf,
  encoders,
  makesStale,
  profileOf,
  unavailable,
  VIDEO_CODECS,
} from './profile-data';

const BACKENDS = [
  Backend.NVENC,
  Backend.QSV,
  Backend.VAAPI,
  Backend.VIDEOTOOLBOX,
  Backend.AMF,
  Backend.V4L2M2M,
  Backend.RKMPP,
];

/** What a new profile starts as. */
function blank(kind: Kind): TranscodeProfile {
  return create(
    TranscodeProfileSchema,
    kind === Kind.AUDIO
      ? {
          kind,
          enabled: true,
          audio: { codec: 1, bitrateBps: 160_000n, channels: 2, sampleRateHz: 48_000 },
          audioTracks: { mode: TrackMode.ALL },
        }
      : {
          kind: Kind.VIDEO,
          enabled: true,
          video: {
            codec: VideoCodec.H264,
            width: 1920,
            height: 1080,
            bitrateBps: 6_000_000n,
            maxBitrateBps: 9_000_000n,
            preset: 'medium',
            pixelFormat: 'yuv420p',
          },
          dynamicRangeHandling: Dynamic.TONEMAP,
          skipIfSourceSmaller: true,
        },
  );
}

/** Creates a profile, or shows and changes one. */
@Component({
  selector: 'app-profile-editor',
  imports: [RouterLink, Toggle],
  templateUrl: './profile-editor.html',
})
export class ProfileEditor {
  private readonly api = inject(ApiClient);
  private readonly router = inject(Router);
  private readonly toasts = inject(Toasts);
  protected readonly manages = inject(Auth).can(Permission.SERVER_MANAGE);

  /** From the route: the profile to change. */
  readonly profile = input<string>();
  /** From the query, for a new one: its kind, or the profile to copy. */
  readonly kind = input<string>();
  readonly from = input<string>();

  protected readonly data = new Loaded<TranscodeProfile>();
  protected readonly draft = signal<Draft | null>(null);
  private readonly capabilities = signal<TranscodeCapabilities | null>(null);
  protected readonly saving = signal(false);
  protected readonly error = signal('');
  private readonly failure = signal<ApiError | null>(null);
  private readonly badSelector = signal(false);

  protected readonly creating = computed(() => !this.profile());
  protected readonly Kind = Kind;
  protected readonly TrackMode = TrackMode;
  protected readonly HardwareMode = HardwareMode;
  protected readonly videoCodecs = VIDEO_CODECS;
  protected readonly audioCodecs = AUDIO_CODECS;
  protected readonly dynamicRanges = [
    { value: Dynamic.PASSTHROUGH_OR_TONEMAP, label: 'Keep HDR where the codec can, else tonemap' },
    { value: Dynamic.TONEMAP, label: 'Tonemap HDR to SDR' },
    { value: Dynamic.PRESERVE, label: 'Keep HDR, or fail' },
  ];
  protected readonly trackModes = [
    { value: TrackMode.ALL, label: 'Every track' },
    { value: TrackMode.DEFAULT_ONLY, label: 'The default track' },
    { value: TrackMode.BY_LANGUAGE, label: 'These languages' },
    { value: TrackMode.ORIGINAL_PLUS_PREFERRED, label: 'The original and these languages' },
  ];
  protected readonly channelChoices = [1, 2, 6, 8];
  protected readonly sampleRates = [44_100, 48_000, 96_000];
  protected readonly pixelFormats = ['yuv420p', 'yuv420p10le'];
  protected readonly presets = [
    'ultrafast',
    'veryfast',
    'faster',
    'fast',
    'medium',
    'slow',
    'slower',
    'veryslow',
  ];

  protected readonly videoEncoders = computed(() => {
    const d = this.draft()!;
    return encoders(this.capabilities(), d.videoEncoder, { video: d.videoCodec });
  });
  protected readonly audioEncoders = computed(() => {
    const d = this.draft()!;
    return encoders(this.capabilities(), d.audioEncoder, { audio: d.audioCodec });
  });

  /** The acceleration backends, each saying whether it is there to be had. */
  protected readonly backends = computed(() => {
    const known = this.capabilities()?.accelerators ?? [];
    return BACKENDS.map((value) => {
      const of = known.filter((a) => a.backend === value);
      const here = of.find((a) => !unavailable(a)) ?? of[0];
      const note = here ? unavailable(here) : ' (no worker has it)';
      return { value, label: backendName(value) + (this.capabilities() ? note : '') };
    });
  });

  protected readonly staleWarning = computed(() => {
    const profile = this.data.value();
    const draft = this.draft();
    return (
      !!profile &&
      !!draft &&
      !this.creating() &&
      profile.renditionCount > 0 &&
      makesStale(draftOf(profile), draft)
    );
  });

  protected readonly dirty = computed(() => {
    const profile = this.data.value();
    const draft = this.draft();
    return (
      !!draft && (this.creating() || (!!profile && changes(draftOf(profile), draft).length > 0))
    );
  });

  constructor() {
    void this.api
      .get(TranscodeCapabilitiesSchema, '/v1/transcodeCapabilities')
      .then((c) => this.capabilities.set(c))
      .catch(() => undefined);
    effect(() => {
      this.profile();
      this.from();
      this.kind();
      untracked(() => void this.load());
    });
  }

  protected async load(): Promise<void> {
    this.data.clear();
    this.draft.set(null);
    this.error.set('');
    this.failure.set(null);
    const id = this.profile() ?? this.from();
    await this.data.load(
      async () =>
        id
          ? this.api.get(TranscodeProfileSchema, url`/v1/transcodeProfiles/${id}`)
          : blank(this.kind() === 'audio' ? Kind.AUDIO : Kind.VIDEO),
      'There is no such profile.',
    );
    const profile = this.data.value();
    if (!profile) {
      return;
    }
    const draft = draftOf(profile);
    if (this.from()) {
      draft.id = '';
      draft.displayName = `${draft.displayName} copy`;
    }
    this.draft.set(draft);
  }

  protected edit(change: Partial<Draft>): void {
    this.draft.update((draft) => ({ ...draft!, ...change }));
  }

  protected toggleBackend(value: Backend, on: boolean): void {
    const backends = this.draft()!.backends.filter((b) => b !== value);
    this.edit({ backends: on ? [...backends, value] : backends });
  }

  protected toggleCodec(value: VideoCodec, on: boolean): void {
    const codecs = this.draft()!.hardwareCodecs.filter((c) => c !== value);
    this.edit({ hardwareCodecs: on ? [...codecs, value] : codecs });
  }

  protected problem(field: string): string | undefined {
    if (field === 'workerSelector' && this.badSelector()) {
      return 'Each line must be key=value.';
    }
    return this.failure()?.violation(field);
  }

  protected discard(): void {
    this.draft.set(draftOf(this.data.value()!));
    this.error.set('');
    this.failure.set(null);
    this.badSelector.set(false);
  }

  protected async save(event: Event): Promise<void> {
    event.preventDefault();
    const draft = this.draft()!;
    this.badSelector.set(!readLabels(draft.selector));
    this.error.set('');
    this.failure.set(null);
    if (this.badSelector()) {
      return;
    }
    this.saving.set(true);
    try {
      const value = profileOf(draft);
      if (this.creating()) {
        await this.api.post(
          TranscodeProfileSchema,
          '/v1/transcodeProfiles',
          { schema: TranscodeProfileSchema, value },
          { query: { id: draft.id.trim() } },
        );
        this.toasts.show('Created.', 'success');
        await this.router.navigateByUrl('/jobs/profiles');
        return;
      }
      const profile = this.data.value()!;
      const saved = await this.api.patch(
        TranscodeProfileSchema,
        url`/v1/transcodeProfiles/${profile.id}`,
        { ...value, etag: profile.etag },
        changes(draftOf(profile), draft),
      );
      this.data.value.set(saved);
      this.draft.set(draftOf(saved));
      this.toasts.show('Saved.', 'success');
    } catch (error) {
      if (error instanceof ApiError && error.status === 'ABORTED') {
        await this.load();
        this.error.set(
          'The profile was changed meanwhile. It was read again: make your changes anew.',
        );
      } else {
        this.failure.set(error instanceof ApiError ? error : null);
        this.error.set(errorMessage(error));
      }
    } finally {
      this.saving.set(false);
    }
  }
}
