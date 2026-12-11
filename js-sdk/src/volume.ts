/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { DevBox } from './client.js';
import type { VolumeInfo } from './models.js';

/** Options for the static {@link Volume} helpers. */
export interface VolumeOptions {
  /** Connection to route requests through; defaults to a lazily created
   * `new DevBox()` resolved from DEVBOX_/E2B_ environment variables. */
  client?: DevBox;
}

/**
 * Top-level volume handle, aligned with e2b's `import { Volume };
 * Volume.create(...)`. Holds only the identity of a volume; the backend v1
 * has no volume content API, so there are no instance operations.
 */
export class Volume {
  readonly name: string;
  readonly volumeId?: string;

  constructor(info: VolumeInfo) {
    this.name = info.name;
    this.volumeId = info.volumeId;
  }

  /** Creates a persistent volume and returns a {@link Volume} handle. */
  static async create(name: string, opts?: VolumeOptions): Promise<Volume> {
    const info = await volumeClient(opts).create(name);
    return new Volume(info);
  }

  /** Lists every volume owned by the caller. */
  static async list(opts?: VolumeOptions): Promise<VolumeInfo[]> {
    return volumeClient(opts).list();
  }

  /** Fetches one volume by ID; rejects with VolumeNotFoundError when absent. */
  static async getInfo(volumeId: string, opts?: VolumeOptions): Promise<VolumeInfo> {
    return volumeClient(opts).getInfo(volumeId);
  }
}

// The SDK has no global default-client registry; the static helpers fall back
// to one lazily created DevBox resolved from environment variables and keep
// it alive for the process lifetime to reuse its transport connections.
let defaultClient: DevBox | undefined;

function volumeClient(opts?: VolumeOptions): DevBox['volumes'] {
  let client = opts?.client;
  if (!client) {
    defaultClient ??= new DevBox();
    client = defaultClient;
  }
  return client.volumes;
}
