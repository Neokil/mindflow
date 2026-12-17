import { useEffect, useState } from "react";
import { api } from "../../api";
import type { OIDCConfig, OIDCSettings as Settings } from "../../api";
import { ErrorMessage, Spinner } from "../../ui";

export default function OIDCSettings({ saved }: { saved: () => void }) {
  const [settings, setSettings] = useState<Settings>();
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const load = () => api<Settings>("/admin/oidc").then(setSettings);
  useEffect(() => {
    load().catch((e) => setError(e.message));
  }, []);
  if (!settings) return error ? <ErrorMessage message={error} /> : <Spinner />;
  const { config } = settings;
  const update = (change: Partial<OIDCConfig>) => {
    setMessage("");
    setSettings({ ...settings, config: { ...config, ...change } });
  };
  const field = (
    key: "issuer" | "clientId" | "buttonLabel" | "adminGroup" | "groupsClaim",
  ) => ({
    value: config[key],
    onChange: (event: { target: { value: string } }) =>
      update({ [key]: event.target.value }),
  });
  async function save() {
    if (
      config.disablePasswordLogin &&
      !confirm(
        "Disable password sign-in? If the provider stops working, you need the server command line to get back in.",
      )
    )
      return;
    setBusy(true);
    setError("");
    setMessage("");
    try {
      await api("/admin/oidc", "PUT", config);
      await load();
      saved();
      setMessage("Settings saved.");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <form
      onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}
    >
      <label className="switch-option">
        <input
          type="checkbox"
          role="switch"
          checked={config.enabled}
          onChange={(event) => update({ enabled: event.target.checked })}
        />
        Enable OpenID Connect sign-in
      </label>
      {config.enabled && (
        <>
          <p className="muted">
            Register this redirect URI at your provider:{" "}
            <code className="redirect-uri">{settings.redirectUri}</code>
          </p>
          <label>
            Issuer URL
            <input
              type="url"
              required
              placeholder="https://auth.example.com"
              {...field("issuer")}
            />
          </label>
          <div className="form-row">
            <label>
              Client ID
              <input required autoComplete="off" {...field("clientId")} />
            </label>
            <label>
              Client secret
              <input
                type="password"
                autoComplete="new-password"
                required={!settings.secretConfigured}
                placeholder={
                  settings.secretConfigured
                    ? "Leave blank to keep existing"
                    : ""
                }
                value={config.clientSecret || ""}
                onChange={(event) =>
                  update({ clientSecret: event.target.value })
                }
              />
            </label>
          </div>
          <label>
            Button label
            <input
              maxLength={60}
              placeholder="OpenID Connect"
              {...field("buttonLabel")}
            />
          </label>
          <div className="form-row">
            <label>
              Administrator group
              <input placeholder="Optional" {...field("adminGroup")} />
            </label>
            <label>
              Groups claim
              <input placeholder="groups" {...field("groupsClaim")} />
            </label>
          </div>
          <p className="muted">
            With an administrator group, every provider sign-in sets the role
            from group membership. Without one, roles are managed here.
          </p>
          <p className="muted">
            Anyone your provider lets through gets an account, matched by
            verified email.
          </p>
          <label className="switch-option">
            <input
              type="checkbox"
              role="switch"
              checked={config.disablePasswordLogin}
              onChange={(event) =>
                update({ disablePasswordLogin: event.target.checked })
              }
            />
            Disable password sign-in, invitations and password resets
          </label>
        </>
      )}
      <ErrorMessage message={error} />
      {message && (
        <p className="success" role="status">
          {message}
        </p>
      )}
      <div className="form-actions">
        <button className="primary" disabled={busy}>
          {busy ? <Spinner /> : "Save settings"}
        </button>
      </div>
    </form>
  );
}
