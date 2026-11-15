export const logger = {
  debug: (..._args: unknown[]) => {},
  info: (..._args: unknown[]) => {},
  warn: (..._args: unknown[]) => {},
  error: (...args: unknown[]) => console.error(...args),
  logUpstreamConfig: (..._args: unknown[]) => {},
};