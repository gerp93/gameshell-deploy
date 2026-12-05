// Where the web server's secrets live, in words ("Infisical vault: project
// gameshell, environment prod, path /"), asked of the server once. Only the web
// UI shows it; the desktop app never asks (its secrets are typed in or come from
// the OS keychain), so nothing here changes how it behaves.

import { IS_WEB, getSecretsInfo } from "./api";

let source = "the server's environment";
let path = "";

// Resolves once the server has answered (or failed to, in which case the
// default wording stays). Never rejects.
export const secretsSourceLoaded: Promise<void> = IS_WEB
  ? getSecretsInfo()
      .then((info) => {
        if (info.source) source = info.source;
        path = info.path ?? "";
      })
      .catch(() => {})
  : Promise.resolve();

export function secretsSource(): string {
  return source;
}

// Where one secret sits: "gameshell/prod/NAME" when the server says its path
// prefix, otherwise the general source text.
export function secretPlace(name: string): string {
  return path ? `${path}/${name}` : source;
}
