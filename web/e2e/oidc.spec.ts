import { expect, test } from "@playwright/test";
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { activate, login } from "./helpers";

// A minimal identity provider that approves every request for one person.
async function provider() {
  const { privateKey, publicKey } = generateKeyPairSync("rsa", {
    modulusLength: 2048,
  });
  const encode = (value: unknown) =>
    Buffer.from(JSON.stringify(value)).toString("base64url");
  const person = {
    sub: "browser-person",
    email: "owner@test.invalid",
    email_verified: true,
  };
  let issuer = "";
  let nonce = "";
  let challenge = "";
  const server = createServer(async (request, response) => {
    const url = new URL(request.url || "/", issuer);
    const reply = (value: unknown) => {
      response.setHeader("Content-Type", "application/json");
      response.end(JSON.stringify(value));
    };
    if (url.pathname === "/.well-known/openid-configuration")
      reply({
        issuer,
        authorization_endpoint: `${issuer}/authorize`,
        token_endpoint: `${issuer}/token`,
        userinfo_endpoint: `${issuer}/userinfo`,
        jwks_uri: `${issuer}/keys`,
        id_token_signing_alg_values_supported: ["RS256"],
      });
    else if (url.pathname === "/keys")
      reply({ keys: [{ ...publicKey.export({ format: "jwk" }), kid: "k" }] });
    else if (url.pathname === "/authorize") {
      nonce = url.searchParams.get("nonce") || "";
      challenge = url.searchParams.get("code_challenge") || "";
      const target = new URL(url.searchParams.get("redirect_uri")!);
      target.searchParams.set("code", "code");
      target.searchParams.set("state", url.searchParams.get("state")!);
      response.writeHead(302, { Location: target.href }).end();
    } else if (url.pathname === "/userinfo") reply(person);
    else if (url.pathname === "/token") {
      let body = "";
      for await (const chunk of request) body += chunk;
      const verifier = new URLSearchParams(body).get("code_verifier") || "";
      if (
        createHash("sha256").update(verifier).digest("base64url") !== challenge
      ) {
        response.writeHead(400).end();
        return;
      }
      const now = Math.floor(Date.now() / 1000);
      const payload = `${encode({ alg: "RS256", kid: "k" })}.${encode({ iss: issuer, aud: "mindflow", sub: person.sub, nonce, iat: now, exp: now + 60 })}`;
      const signature = sign("sha256", Buffer.from(payload), privateKey);
      reply({
        access_token: "access",
        token_type: "Bearer",
        id_token: `${payload}.${signature.toString("base64url")}`,
      });
    } else response.writeHead(404).end();
  });
  await new Promise<void>((done) => server.listen(0, "127.0.0.1", done));
  issuer = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  return { issuer, close: () => server.close() };
}

test("an administrator enables OIDC, links their account and signs in with it", async ({
  page,
}) => {
  const identity = await provider();
  const click = (name: string) =>
    activate(page, page.getByRole("button", { name, exact: true }));
  await login(page);
  const { csrf } = await (await page.request.get("/api/v1/auth/me")).json();
  try {
    await click("Administration");
    await click("OIDC");
    await expect(page.getByLabel("Issuer URL")).toBeHidden();
    await page.getByRole("switch", { name: "Enable OpenID Connect" }).check();
    await page.getByLabel("Issuer URL").fill(identity.issuer);
    await page.getByLabel("Client ID").fill("mindflow");
    await page.getByLabel("Client secret").fill("browser-secret");
    await page.getByLabel("Button label").fill("Test ID");
    await click("Save settings");
    await expect(page.getByText("Settings saved.")).toBeVisible();
    await click("Close dialog");

    await click("Your profile");
    await click("Link Test ID account");
    await expect(page.getByText("Your account is linked.")).toBeVisible();
    await click("Close dialog");

    await click("Sign out");
    await activate(
      page,
      page.getByRole("link", { name: "Continue with Test ID" }),
    );
    await expect(
      page.getByRole("button", { name: "Your profile", exact: true }),
    ).toBeVisible();
  } finally {
    // Other tests share this server and sign in with a password.
    await page.context().clearCookies();
    await login(page);
    const current = await (await page.request.get("/api/v1/auth/me")).json();
    await page.request.delete("/api/v1/auth/oidc/link", {
      headers: { "X-CSRF-Token": current.csrf || csrf },
    });
    const restored = await page.request.put("/api/v1/admin/oidc", {
      headers: { "X-CSRF-Token": current.csrf || csrf },
      data: {
        enabled: false,
        disablePasswordLogin: false,
        issuer: "",
        clientId: "",
        buttonLabel: "",
        adminGroup: "",
        groupsClaim: "",
      },
    });
    expect(restored.ok()).toBe(true);
    identity.close();
  }
});
