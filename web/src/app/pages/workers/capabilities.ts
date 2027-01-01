import { DatePipe } from '@angular/common';
import { Component, computed, inject } from '@angular/core';
import { RouterLink } from '@angular/router';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import {
  type TranscodeCapabilities,
  TranscodeCapabilities_Availability as Availability,
  type TranscodeCapabilities_Capability as Capability,
  TranscodeCapabilitiesSchema,
} from '@gen/fractal/v1/capabilities_pb';
import { Permission } from '@gen/fractal/v1/user_pb';

import { ApiClient } from '../../core/api/client';
import { Auth } from '../../core/auth/auth';
import { StateTag } from '../../shared/state-tag';
import { follow, Loaded } from '../detail/resource';
import { backendName } from './worker-data';

/** What the workers, present and remembered, can do. */
@Component({
  selector: 'app-capabilities',
  imports: [DatePipe, RouterLink, StateTag],
  templateUrl: './capabilities.html',
})
export class Capabilities {
  private readonly api = inject(ApiClient);
  /** Only they may look at a worker. */
  protected readonly manages = inject(Auth).can(Permission.SERVER_MANAGE);

  protected readonly data = new Loaded<TranscodeCapabilities>();
  protected readonly backend = backendName;

  protected readonly groups = computed(() => {
    const c = this.data.value()!;
    return [
      { title: 'Video encoders', list: c.videoEncoders, none: 'No worker has a video encoder.' },
      { title: 'Audio encoders', list: c.audioEncoders, none: 'No worker has an audio encoder.' },
      {
        title: 'Speech models',
        list: c.whisperModels,
        none: c.downloadableWhisperModels.length
          ? 'None yet. A worker downloads a model when it first needs it.'
          : 'No worker has a speech model.',
      },
    ];
  });

  constructor() {
    // Told of workers coming and going only where that may be heard.
    follow(
      () => (this.manages ? ['workers'] : []),
      () => void this.load(),
    );
    void this.load();
  }

  protected load(): Promise<void> {
    return this.data.load(() =>
      this.api.get(TranscodeCapabilitiesSchema, '/v1/transcodeCapabilities'),
    );
  }

  protected availability(of: { availability: Availability }): string {
    return Availability[of.availability];
  }

  protected seen(of: Pick<Capability, 'lastSeenTime'>): Date | null {
    return of.lastSeenTime ? timestampDate(of.lastSeenTime) : null;
  }
}
