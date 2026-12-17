// The provider sends the browser back with a result in the URL fragment. It is
// read once, before routing starts, and replaced by the page the user came from.
const returnKey = "mindflow-oidc-return";

const messages: Record<string, string> = {
  account_unavailable: "This account is unavailable.",
  denied: "The provider did not authorize the sign-in.",
  email_unverified: "Your provider has not verified your email address.",
  expired: "This sign-in expired. Please try again.",
  identity_conflict:
    "That provider identity or account is already linked elsewhere.",
  oidc_disabled: "OpenID Connect sign-in is disabled.",
  rate_limit: "Too many attempts. Please retry in a minute.",
};

function consume() {
  const match = /^#(oidc-linked|oidc-signed-in|oidc-error)(?:\/(\w+))?$/.exec(
    location.hash,
  );
  if (!match) return { linked: false, error: "" };
  history.replaceState(
    null,
    "",
    sessionStorage.getItem(returnKey) || location.pathname,
  );
  sessionStorage.removeItem(returnKey);
  return {
    linked: match[1] === "oidc-linked",
    error:
      match[1] === "oidc-error"
        ? messages[match[2]] ||
          "Sign-in with your provider failed. Please retry."
        : "",
  };
}

export const oidcResult = consume();

export function rememberLocation() {
  if (location.hash) sessionStorage.setItem(returnKey, location.hash);
}
