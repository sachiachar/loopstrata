from ..base import describe

# Only client credentials: the controller signs in as a client of the realm `master`.
DRIVER = describe("Keycloak", "An open-source identity provider. Each Org gets a realm, with an issuer of its own.", keys=[["client-id", "client-secret"]], issuer_per_org=True)
