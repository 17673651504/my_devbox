/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { ProtocolError } from '../errors.js';

export type WireObject = Record<string, unknown>;

export function objectValue(
  value: unknown,
  message = 'DevBox returned an invalid object response',
): WireObject {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new ProtocolError(message);
  }
  return value as WireObject;
}

export function objectItems(value: unknown): WireObject[] {
  if (!Array.isArray(value)) {
    throw new ProtocolError('DevBox returned an invalid list response');
  }
  return value.map((item) => objectValue(item));
}

export function pick(value: WireObject, ...keys: string[]): unknown {
  for (const key of keys) {
    // hasOwn, not `in`: `in` walks the prototype chain, so "constructor"
    // would return inherited Object members instead of failing.
    if (Object.hasOwn(value, key)) {
      return value[key];
    }
  }
  throw new ProtocolError(`DevBox response field is missing: ${keys[0]}`);
}

export function pickOr(value: WireObject, fallback: unknown, ...keys: string[]): unknown {
  for (const key of keys) {
    if (Object.hasOwn(value, key)) {
      return value[key];
    }
  }
  return fallback;
}

export function stringValue(value: unknown): string {
  if (value === undefined || value === null) {
    throw new ProtocolError('DevBox response string is missing');
  }
  return String(value);
}

export function optionalString(value: unknown): string | undefined {
  return value === undefined || value === null || value === '' ? undefined : String(value);
}

export function numberValue(value: unknown): number {
  const number = Number(value);
  if (!Number.isFinite(number)) {
    throw new ProtocolError('DevBox response value is not a number');
  }
  return number;
}

export function optionalNumber(value: unknown): number | undefined {
  return value === undefined || value === null ? undefined : numberValue(value);
}

export function dateValue(value: unknown): Date {
  if (value instanceof Date && !Number.isNaN(value.getTime())) {
    return value;
  }
  let input: number | string = typeof value === 'number' ? value * 1000 : String(value);
  if (
    typeof input === 'string' &&
    /^\d{4}-\d{2}-\d{2}T/.test(input) &&
    !/(?:Z|[+-]\d{2}:?\d{2})$/i.test(input)
  ) {
    input += 'Z';
  }
  const date = new Date(input);
  if (Number.isNaN(date.getTime())) {
    throw new ProtocolError('DevBox returned an invalid timestamp');
  }
  return date;
}

export function optionalDate(value: unknown): Date | undefined {
  return value === undefined || value === null || value === '' ? undefined : dateValue(value);
}

export function stringArray(value: unknown): string[] {
  return Array.isArray(value) ? value.map(String) : [];
}

export function stringRecord(value: unknown): Record<string, string> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return {};
  }
  return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, String(item)]));
}

const IDEMPOTENCY_KEY_PATTERN = /^[a-z0-9-]{1,255}$/;

/**
 * Validates a caller-provided `Idempotency-Key`: 1-255 lowercase ASCII
 * letters, digits or hyphens (e.g. a lowercase UUID).
 */
export function resolveIdempotencyKey(key: string | undefined): string | undefined {
  if (key === undefined) {
    return undefined;
  }
  if (!IDEMPOTENCY_KEY_PATTERN.test(key)) {
    throw new TypeError(
      'Invalid idempotencyKey: expected 1-255 lowercase letters, digits or hyphens.',
    );
  }
  return key;
}

/**
 * Sandbox identifiers are opaque 1-128 character tokens of [A-Za-z0-9_-];
 * the whitelist keeps "." / ".." out of request paths.
 */
const IDENTIFIER_PATTERN = /^[A-Za-z0-9_-]{1,128}$/;

export function identifier(value: string): string {
  if (!IDENTIFIER_PATTERN.test(value)) {
    throw new TypeError('identifier must be 1-128 characters of [A-Za-z0-9_-]');
  }
  return value;
}

export function checkedTimeout(value: number): number {
  if (!Number.isSafeInteger(value) || value < 10 || value > 86400) {
    throw new RangeError('timeout must be an integer between 10 and 86400 seconds');
  }
  return value;
}
