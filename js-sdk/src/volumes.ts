/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { type DevBoxErrorOptions, NotFoundError, VolumeNotFoundError } from './errors.js';
import type { Transport } from './internal/transport.js';
import { identifier, objectItems, objectValue } from './internal/wire.js';
import { parseVolumeInfo, type VolumeInfo } from './models.js';

/** Volume names accepted by the Manager API: [a-zA-Z0-9_-]+. */
const VOLUME_NAME_PATTERN = /^[a-zA-Z0-9_-]+$/;

/** Validates a volume name locally, mirroring the backend contract so an
 * invalid name fails fast instead of round-tripping a 400. */
export function volumeName(name: string): string {
  if (typeof name !== 'string' || !VOLUME_NAME_PATTERN.test(name)) {
    throw new TypeError('volume name must be 1+ characters of [a-zA-Z0-9_-]');
  }
  return name;
}

/** Volume operations against the Manager API. Accessed via {@link DevBox.volumes}.
 * The backend v1 has no volume delete (or content) endpoints. */
export class Volumes {
  constructor(private readonly transport: Transport) {}

  /** Creates a persistent storage volume; duplicate names are rejected with 400. */
  async create(name: string): Promise<VolumeInfo> {
    const value = await this.transport.request('POST', '/volumes', {
      json: { name: volumeName(name) },
    });
    return parseVolumeInfo(objectValue(value));
  }

  /** Fetches one volume by ID; rejects with VolumeNotFoundError when absent. */
  async get(volumeId: string): Promise<VolumeInfo> {
    return this.fetch(volumeId);
  }

  /** Alias of {@link get}, matching the e2b static naming. */
  async getInfo(volumeId: string): Promise<VolumeInfo> {
    return this.fetch(volumeId);
  }

  /** Lists every volume owned by the caller. */
  async list(): Promise<VolumeInfo[]> {
    const value = await this.transport.request('GET', '/volumes');
    return objectItems(value).map(parseVolumeInfo);
  }

  private async fetch(volumeId: string): Promise<VolumeInfo> {
    try {
      const value = await this.transport.request('GET', `/volumes/${identifier(volumeId)}`);
      return parseVolumeInfo(objectValue(value));
    } catch (error) {
      throw error instanceof NotFoundError && !(error instanceof VolumeNotFoundError)
        ? new VolumeNotFoundError(error.message, volumeNotFoundOptions(error))
        : error;
    }
  }
}

/** Copies a NotFoundError's fields into VolumeNotFoundError options, keeping
 * the original error as `cause`. */
function volumeNotFoundOptions(error: NotFoundError): DevBoxErrorOptions {
  return {
    code: error.code,
    statusCode: error.statusCode,
    target: error.target,
    details: [...error.details],
    requestId: error.requestId,
    retryAfter: error.retryAfter,
    cause: error,
  };
}
