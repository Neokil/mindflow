import { useEffect, useState } from "react";
import { api } from "../../api";
import { ErrorMessage } from "../../ui";
import { oidcResult, rememberLocation } from "./oidcReturn";

type Status = {
  enabled: boolean;
  buttonLabel: string;
  linked: boolean;
  canUnlink: boolean;
};

export default function OIDCLink() {
  const [status, setStatus] = useState<Status>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(oidcResult.error);
  useEffect(
    () => () => {
      // Report the provider's answer only once.
      oidcResult.error = "";
    },
    [],
  );
  useEffect(() => {
    api<Status>("/auth/oidc/link")
      .then(setStatus)
      .catch((e) => setError(e.message));
  }, []);
  async function act(fn: () => Promise<unknown>) {
    setBusy(true);
    setError("");
    try {
      await fn();
    } catch (e) {
      setError((e as Error).message);
      setBusy(false);
    }
  }
  if (!status?.enabled) return <ErrorMessage message={error} />;
  return (
    <>
      <hr />
      <h3>OpenID Connect</h3>
      {status.linked ? (
        <>
          <p className="success" role="status">
            Your account is linked.
          </p>
          {status.canUnlink && (
            <button
              className="secondary"
              disabled={busy}
              onClick={() =>
                act(async () => {
                  await api("/auth/oidc/link", "DELETE");
                  setStatus({ ...status, linked: false, canUnlink: false });
                  setBusy(false);
                })
              }
            >
              Unlink account
            </button>
          )}
        </>
      ) : (
        <button
          className="secondary"
          disabled={busy}
          onClick={() =>
            act(async () => {
              const result = await api<{ url: string }>(
                "/auth/oidc/link",
                "POST",
                {},
              );
              rememberLocation();
              location.assign(result.url);
            })
          }
        >
          Link {status.buttonLabel || "OpenID Connect"} account
        </button>
      )}
      <ErrorMessage message={error} />
    </>
  );
}
