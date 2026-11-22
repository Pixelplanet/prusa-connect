// A saved password or token is kept only for the address it was saved for.
// The process refuses to send one anywhere else, so the forms ask for it
// again as soon as the address changes. These answer, as the process does,
// whether an address is still the saved one.
import type { PlugSettings } from './api';

type Broker = Pick<
  PlugSettings,
  'mqtt_builtin' | 'mqtt_host' | 'mqtt_port' | 'mqtt_tls'
>;

const same = (a: string | undefined, b: string | undefined): boolean =>
  (a ?? '').trim().toLowerCase() === (b ?? '').trim().toLowerCase();

/**
 * Whether `next` sends the MQTT password where `saved` sends it. The built-in
 * broker runs inside the extension, so its password leaves for nowhere.
 */
export const sameBroker = (
  saved: Partial<Broker> | undefined,
  next: Partial<Broker>,
): boolean => {
  if (next.mqtt_builtin === true) return true;
  if (saved === undefined || saved.mqtt_builtin === true) return false;

  return (
    same(saved.mqtt_host, next.mqtt_host) &&
    saved.mqtt_port === next.mqtt_port &&
    saved.mqtt_tls === next.mqtt_tls
  );
};

/** The scheme, host and port of a Home Assistant URL, or nothing. */
const originOf = (raw: string | undefined): string => {
  const text = (raw ?? '').trim();
  if (text === '') return '';
  try {
    const url = new URL(text.includes('://') ? text : `http://${text}`);

    return `${url.protocol}//${url.host}`.toLowerCase();
  } catch {
    return '';
  }
};

export const sameHaServer = (
  saved: string | undefined,
  next: string | undefined,
): boolean => originOf(saved) === originOf(next);

export const samePlugHost = same;
