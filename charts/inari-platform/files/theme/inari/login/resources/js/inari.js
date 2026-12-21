// Keycloak 26.8.1's password template renders the attempted username with a
// different input id from its visible label. Associate them without changing
// the inherited template, credentials, form actions, or authentication flow.
function labelAttemptedUsername() {
  const input = document.getElementById("kc-attempted-username");
  if (!(input instanceof HTMLInputElement)) return;
  if (input.hasAttribute("aria-label") || input.hasAttribute("aria-labelledby")) return;

  const label = document.querySelector('label[for="username"]');
  if (!(label instanceof HTMLLabelElement)) return;
  if (!label.id) label.id = "kc-attempted-username-label";
  input.setAttribute("aria-labelledby", label.id);
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", labelAttemptedUsername, { once: true });
} else {
  labelAttemptedUsername();
}
