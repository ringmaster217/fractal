import {
  HardwareAccelerationSettings_Backend as Backend,
  HardwareAccelerationSettings_Mode as Mode,
  VideoEncodeSpec_Codec,
} from '@gen/fractal/v1/encoding_pb';
import { Image_Type } from '@gen/fractal/v1/image_pb';
import { Marker_Type } from '@gen/fractal/v1/marker_pb';
import {
  TranscodingSettings_StoragePlacementPolicy as Placement,
  TranscriptionSettings_ComputeType as ComputeType,
  TranscriptionSettings_Device as Device,
  TranscriptionSettings_WhisperModel as WhisperModel,
} from '@gen/fractal/v1/settings_pb';

export interface Option {
  value: number;
  label: string;
}

export type Kind =
  | 'text'
  | 'secret'
  | 'int'
  | 'float'
  | 'duration'
  | 'bytes'
  | 'bool'
  | 'enum'
  | 'enums'
  | 'strings'
  | 'numbers'
  | 'videoProfiles'
  | 'audioProfiles'
  | 'storage';

export interface Field {
  /** As the update mask names it: "transcoding.segmentDuration". */
  path: string;
  label: string;
  kind: Kind;
  hint?: string;
  options?: Option[];
}

export interface Section {
  title?: string;
  hint?: string;
  /** Where what the section chooses from is managed, which needs TRANSCODE_MANAGE. */
  link?: { path: string; label: string };
  fields: Field[];
}

export interface SettingsTab {
  id: string;
  label: string;
  sections: Section[];
}

/** The values of an enum but its unspecified zero, named as written here. */
function options(values: object, labels: Record<number, string> = {}): Option[] {
  return Object.entries(values)
    .filter((entry): entry is [string, number] => typeof entry[1] === 'number' && entry[1] !== 0)
    .map(([name, value]) => ({ value, label: labels[value] ?? name }));
}

/** A model as its files and the workers name it: "base.en", "large-v3-turbo". */
export function modelName(model: WhisperModel): string {
  return WhisperModel[model].toLowerCase().replace(/_en$/, '.en').replaceAll('_', '-');
}

const MODELS = options(WhisperModel).map((o) => ({
  value: o.value,
  label: o.value === WhisperModel.CUSTOM ? 'Another model…' : modelName(o.value),
}));

/** The twelve tabs, with every setting that can be written. */
export const TABS: SettingsTab[] = [
  {
    id: 'general',
    label: 'General',
    sections: [
      {
        fields: [
          { path: 'serverName', label: 'Server name', kind: 'text' },
          {
            path: 'metadataLanguage',
            label: 'Metadata language',
            kind: 'text',
            hint: 'A language tag, such as en or pt-BR.',
          },
          {
            path: 'metadataRegion',
            label: 'Metadata region',
            kind: 'text',
            hint: 'Two letters, such as US, or empty.',
          },
          { path: 'tmdbApiKey', label: 'TMDB API key', kind: 'secret' },
        ],
      },
      {
        title: 'Updates',
        fields: [
          {
            path: 'updates.installAutomatically',
            label: 'Install new versions automatically',
            kind: 'bool',
            hint: 'Once nothing is being watched or scanned. Workers follow the server.',
          },
          {
            path: 'updates.checkInterval',
            label: 'Check for new versions every',
            kind: 'duration',
            hint: '1h to 168h. 0s never checks.',
          },
        ],
      },
    ],
  },
  {
    id: 'transcoding',
    label: 'Transcoding',
    sections: [
      {
        title: 'Default profiles',
        hint: 'Used by a job when no profiles are chosen for it. Disabled profiles are left out.',
        link: { path: '/jobs/profiles', label: 'Manage transcode profiles' },
        fields: [
          {
            path: 'transcoding.defaultProfileIds',
            label: 'Default video profiles',
            kind: 'videoProfiles',
          },
          {
            path: 'transcoding.defaultAudioProfileIds',
            label: 'Default audio profiles',
            kind: 'audioProfiles',
          },
        ],
      },
      {
        title: 'Jobs',
        fields: [
          {
            path: 'transcoding.includeTrickplayByDefault',
            label: 'Make preview thumbnails',
            kind: 'bool',
          },
          {
            path: 'transcoding.includeMarkerDetectionByDefault',
            label: 'Detect intros and credits',
            kind: 'bool',
          },
          { path: 'transcoding.includeTranscriptionByDefault', label: 'Transcribe', kind: 'bool' },
          {
            path: 'transcoding.maxConcurrentJobs',
            label: 'Jobs at once',
            kind: 'int',
            hint: 'Across all workers. 0 is no limit.',
          },
          {
            path: 'transcoding.maxConcurrentTasks',
            label: 'Tasks at once',
            kind: 'int',
            hint: 'Across all workers. 0 is no limit.',
          },
          { path: 'transcoding.defaultTaskMaxAttempts', label: 'Tries of a task', kind: 'int' },
          { path: 'transcoding.segmentDuration', label: 'Segment length', kind: 'duration' },
        ],
      },
      {
        title: 'Storage',
        fields: [
          {
            path: 'transcoding.storagePlacementPolicy',
            label: 'Where new jobs go',
            kind: 'enum',
            options: [
              { value: Placement.MOST_AVAILABLE_BYTES, label: 'The location with the most room' },
              { value: Placement.FIXED, label: 'Always the default location' },
            ],
          },
          {
            path: 'transcoding.defaultStorageLocationId',
            label: 'Default location',
            kind: 'storage',
          },
          {
            path: 'transcoding.deleteRenditionsOnSourceRemoval',
            label: 'Delete transcoded copies when the source file goes missing',
            kind: 'bool',
          },
        ],
      },
      {
        title: 'Hardware acceleration',
        fields: [
          {
            path: 'transcoding.hardwareAcceleration.mode',
            label: 'Use of hardware',
            kind: 'enum',
            options: [
              { value: Mode.DISABLED, label: 'Software only' },
              { value: Mode.PREFERRED, label: 'Hardware where there is some' },
              { value: Mode.REQUIRED, label: 'Only on workers with hardware' },
            ],
          },
          {
            path: 'transcoding.hardwareAcceleration.allowedBackends',
            label: 'Backends',
            kind: 'enums',
            options: options(Backend),
            hint: 'None ticked allows any.',
          },
          {
            path: 'transcoding.hardwareAcceleration.hardwareCodecs',
            label: 'Codecs encoded on hardware',
            kind: 'enums',
            options: options(VideoEncodeSpec_Codec),
            hint: 'None ticked allows every codec.',
          },
          {
            path: 'transcoding.hardwareAcceleration.hardwareDecode',
            label: 'Decode on hardware',
            kind: 'bool',
          },
          {
            path: 'transcoding.hardwareAcceleration.hardwareEncode',
            label: 'Encode on hardware',
            kind: 'bool',
          },
          {
            path: 'transcoding.hardwareAcceleration.allowSoftwareFallback',
            label: 'Fall back to software',
            kind: 'bool',
          },
          {
            path: 'transcoding.hardwareAcceleration.tonemapOnGpu',
            label: 'Convert HDR to SDR on the GPU',
            kind: 'bool',
          },
          {
            path: 'transcoding.hardwareAcceleration.device',
            label: 'GPUs of the built-in worker',
            kind: 'text',
            hint: 'Empty uses every GPU. Or list them, preferred first, separated by commas: paths such as /dev/dri/renderD128, numbers for NVENC, and amd:0, amd:1 and so on for AMD adapters on Windows.',
          },
          {
            path: 'transcoding.hardwareAcceleration.maxConcurrentSessions',
            label: 'Hardware sessions at once',
            kind: 'int',
            hint: '0 is no limit.',
          },
        ],
      },
    ],
  },
  {
    id: 'transcription',
    label: 'Transcription',
    sections: [
      {
        fields: [
          { path: 'transcription.enabled', label: 'Transcribe speech', kind: 'bool' },
          {
            path: 'transcription.model',
            label: 'Model',
            kind: 'enum',
            options: MODELS,
            hint: 'Larger models are more accurate and slower. A worker downloads the one it lacks when it first needs it.',
          },
          {
            path: 'transcription.customModelId',
            label: 'Other model',
            kind: 'text',
            hint: 'Its name, when the model is “Another model”. Only models whisper.cpp publishes are downloaded.',
          },
          {
            path: 'transcription.languageCode',
            label: 'Spoken language',
            kind: 'text',
            hint: 'Empty to detect it.',
          },
          { path: 'transcription.wordTimestamps', label: 'Time every word', kind: 'bool' },
          { path: 'transcription.vadFilter', label: 'Skip silence', kind: 'bool' },
          {
            path: 'transcription.device',
            label: 'Device',
            kind: 'enum',
            options: options(Device, { [Device.AUTO]: 'Automatic' }),
          },
          {
            path: 'transcription.computeType',
            label: 'Precision',
            kind: 'enum',
            options: options(ComputeType),
          },
          { path: 'transcription.beamSize', label: 'Beam size', kind: 'int' },
          {
            path: 'transcription.maxSourceDuration',
            label: 'Longest source',
            kind: 'duration',
          },
        ],
      },
    ],
  },
  {
    id: 'subtitles',
    label: 'Subtitles',
    sections: [
      {
        fields: [
          {
            path: 'subtitles.extractEmbeddedOnScan',
            label: 'Extract subtitles inside video files',
            kind: 'bool',
          },
          {
            path: 'subtitles.preferredLanguageCodes',
            label: 'Languages to extract',
            kind: 'strings',
            hint: 'One per line. Empty extracts all.',
          },
          {
            path: 'subtitles.importSidecarFiles',
            label: 'Import subtitle files beside videos',
            kind: 'bool',
          },
          {
            path: 'subtitles.sidecarExtensions',
            label: 'Subtitle file endings',
            kind: 'strings',
            hint: 'One per line, of .srt, .vtt, .ass and .ssa.',
          },
        ],
      },
      {
        title: 'Alignment',
        fields: [
          { path: 'subtitles.autoAlignOnImport', label: 'Align on import', kind: 'bool' },
          {
            path: 'subtitles.autoAlignOnTranscriptionComplete',
            label: 'Align after transcription',
            kind: 'bool',
          },
          {
            path: 'subtitles.minAlignmentConfidence',
            label: 'Least confidence',
            kind: 'float',
            hint: 'From 0 to 1.',
          },
          { path: 'subtitles.maxAutoOffset', label: 'Largest automatic shift', kind: 'duration' },
          {
            path: 'subtitles.allowRateAdjustmentByDefault',
            label: 'Allow changing the speed of subtitles',
            kind: 'bool',
          },
        ],
      },
    ],
  },
  {
    id: 'scanning',
    label: 'Scanning',
    sections: [
      {
        fields: [
          { path: 'scanning.scanOnStartup', label: 'Scan when the server starts', kind: 'bool' },
          {
            path: 'scanning.scanInterval',
            label: 'Scan every',
            kind: 'duration',
            hint: '0s never scans by the clock.',
          },
          { path: 'scanning.watchFilesystem', label: 'Watch folders for changes', kind: 'bool' },
          {
            path: 'scanning.ignoredPatterns',
            label: 'Ignore',
            kind: 'strings',
            hint: 'One pattern per line, such as *sample* or extras/**.',
          },
        ],
      },
    ],
  },
  {
    id: 'images',
    label: 'Images',
    sections: [
      {
        fields: [
          {
            path: 'imageCache.path',
            label: 'Image folder',
            kind: 'text',
            hint: 'An absolute path, or empty for the data directory.',
          },
          {
            path: 'imageCache.maxSizeBytes',
            label: 'Largest size',
            kind: 'bytes',
            hint: 'Such as 10 GB. 0 is no limit.',
          },
          { path: 'imageCache.downloadOnScan', label: 'Fetch images while scanning', kind: 'bool' },
          {
            path: 'imageCache.cachedTypes',
            label: 'Kinds kept',
            kind: 'enums',
            options: options(Image_Type, {
              [Image_Type.POSTER]: 'Posters',
              [Image_Type.BACKDROP]: 'Backdrops',
              [Image_Type.LOGO]: 'Logos',
              [Image_Type.STILL]: 'Episode stills',
              [Image_Type.BANNER]: 'Banners',
              [Image_Type.PROFILE]: 'People',
              [Image_Type.AVATAR]: 'User pictures',
            }),
          },
          {
            path: 'imageCache.allowAnonymousImages',
            label: 'Serve images without signing in',
            kind: 'bool',
          },
        ],
      },
    ],
  },
  {
    id: 'auth',
    label: 'Sign-in',
    sections: [
      {
        fields: [
          { path: 'auth.minPasswordLength', label: 'Shortest password', kind: 'int' },
          {
            path: 'auth.maxFailedSignInAttempts',
            label: 'Failed sign-ins before lockout',
            kind: 'int',
          },
          { path: 'auth.signInLockoutDuration', label: 'Lockout length', kind: 'duration' },
          { path: 'auth.accessTokenLifetime', label: 'Access token lifetime', kind: 'duration' },
          {
            path: 'auth.refreshTokenLifetime',
            label: 'Signed in without use for',
            kind: 'duration',
          },
          {
            path: 'auth.deliveryTokenLifetime',
            label: 'Playback token lifetime',
            kind: 'duration',
          },
          { path: 'auth.workerTokenLifetime', label: 'Worker token lifetime', kind: 'duration' },
          { path: 'auth.allowApiKeys', label: 'Allow API keys', kind: 'bool' },
        ],
      },
    ],
  },
  {
    id: 'workers',
    label: 'Workers',
    sections: [
      {
        fields: [
          {
            path: 'workers.enableBuiltinWorker',
            label: 'Run a worker in the server',
            kind: 'bool',
          },
          { path: 'workers.builtinWorkerMaxTasks', label: 'Its tasks at once', kind: 'int' },
          { path: 'workers.leaseDuration', label: 'Lease length', kind: 'duration' },
          { path: 'workers.heartbeatInterval', label: 'Heartbeat every', kind: 'duration' },
          {
            path: 'workers.ephemeralRegistrationTtl',
            label: 'Forget a temporary worker after',
            kind: 'duration',
          },
          { path: 'workers.leasePollTimeout', label: 'Longest wait for work', kind: 'duration' },
          {
            path: 'workers.maxLeaseExtensions',
            label: 'Lease extensions',
            kind: 'int',
            hint: '0 is no limit.',
          },
        ],
      },
    ],
  },
  {
    id: 'playback',
    label: 'Playback',
    sections: [
      {
        fields: [
          {
            path: 'playback.maxConcurrentStreamsPerUser',
            label: 'Streams at once per user',
            kind: 'int',
            hint: '0 is no limit.',
          },
          {
            path: 'playback.maxConcurrentStreamsTotal',
            label: 'Streams at once in all',
            kind: 'int',
            hint: '0 is no limit.',
          },
          {
            path: 'playback.terminateOldestOnLimit',
            label: 'At a user’s limit, stop their oldest stream instead of refusing',
            kind: 'bool',
          },
          { path: 'playback.sessionIdleTimeout', label: 'Idle after', kind: 'duration' },
          { path: 'playback.sessionEndTimeout', label: 'Ended after', kind: 'duration' },
          { path: 'playback.sessionRetention', label: 'Keep ended sessions', kind: 'duration' },
        ],
      },
    ],
  },
  {
    id: 'trickplay',
    label: 'Previews',
    sections: [
      {
        fields: [
          { path: 'trickplay.enabled', label: 'Make preview thumbnails', kind: 'bool' },
          { path: 'trickplay.interval', label: 'One every', kind: 'duration' },
          {
            path: 'trickplay.widths',
            label: 'Widths',
            kind: 'numbers',
            hint: 'In pixels, separated by commas.',
          },
          {
            path: 'trickplay.imageFormat',
            label: 'Image format',
            kind: 'text',
            hint: 'jpeg or webp.',
          },
          { path: 'trickplay.jpegQuality', label: 'Quality', kind: 'int' },
          { path: 'trickplay.tileColumns', label: 'Columns per sheet', kind: 'int' },
          { path: 'trickplay.tileRows', label: 'Rows per sheet', kind: 'int' },
        ],
      },
    ],
  },
  {
    id: 'markers',
    label: 'Markers',
    sections: [
      {
        fields: [
          { path: 'markers.enabled', label: 'Mark intros and credits', kind: 'bool' },
          {
            path: 'markers.detectTypes',
            label: 'Detect',
            kind: 'enums',
            options: options(Marker_Type, {
              [Marker_Type.INTRO]: 'Intros',
              [Marker_Type.RECAP]: 'Recaps',
              [Marker_Type.CREDITS]: 'Credits',
              [Marker_Type.PREVIEW]: 'Previews',
              [Marker_Type.COMMERCIAL]: 'Commercials',
            }),
          },
          {
            path: 'markers.minConfidence',
            label: 'Least confidence',
            kind: 'float',
            hint: 'From 0 to 1.',
          },
          { path: 'markers.minIntroDuration', label: 'Shortest intro', kind: 'duration' },
          { path: 'markers.maxIntroDuration', label: 'Longest intro', kind: 'duration' },
          { path: 'markers.deriveFromChapters', label: 'Trust chapter names', kind: 'bool' },
          { path: 'markers.autoDetectOnScan', label: 'Detect after a scan', kind: 'bool' },
        ],
      },
    ],
  },
  {
    id: 'search',
    label: 'Search',
    sections: [
      {
        fields: [
          { path: 'search.fuzzyEnabled', label: 'Forgive misspellings', kind: 'bool' },
          { path: 'search.maxEditDistance', label: 'Most letters wrong', kind: 'int' },
          { path: 'search.indexFilePaths', label: 'Search file paths', kind: 'bool' },
          { path: 'search.indexOverviews', label: 'Search descriptions', kind: 'bool' },
          { path: 'search.suggestLimit', label: 'Suggestions shown', kind: 'int' },
        ],
      },
    ],
  },
];
