/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { type DevBoxOptions, resolveConfig } from './connectionConfig.js';
import type { Transport } from './internal/transport.js';
import { contextFrom, controlTransport, Sandboxes } from './sandbox/sandboxApi.js';
import { Templates } from './templates.js';
import { Volumes } from './volumes.js';

/**
 * Entry point of the SDK; owns the control-plane transport and exposes the
 * `sandboxes` / `templates` / `volumes` namespaces.
 */
export class DevBox {
  readonly sandboxes: Sandboxes;
  readonly templates: Templates;
  readonly volumes: Volumes;
  readonly #transport: Transport;

  /**
   * Credentials come from `options.apiKey` or `DEVBOX_API_KEY` / `E2B_API_KEY`.
   */
  constructor(options: DevBoxOptions = {}) {
    const config = resolveConfig(options);
    this.#transport = controlTransport(config);
    this.sandboxes = new Sandboxes(this.#transport, contextFrom(config));
    this.templates = new Templates(this.#transport);
    this.volumes = new Volumes(this.#transport);
  }

  /** Closes the shared control-plane transport and idle connections. */
  close(): Promise<void> {
    return this.#transport.close();
  }
}
