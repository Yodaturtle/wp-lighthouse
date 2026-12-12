# Security

## Reporting vulnerabilities

Please report vulnerabilities **confidentially** through “Report a vulnerability” on the **Security** tab of this repository (GitHub private vulnerability reporting). Please do not open a public issue and do not publish details before a fix has been released.

Helpful details: the affected version, the affected part (Lighthouse, Connector, Restore plugin, Gateway), a description of the impact and steps to reproduce.

## Supported versions

Fixes go into the latest released version. Older versions are not maintained. Lighthouse and the connector should be kept up to date together; Lighthouse ships the matching connector.

## Scope

Lighthouse manages WordPress sites remotely. Whoever controls an instance controls the paired sites. The security model is described in the README; an instance belongs behind TLS and a sign-in with a second factor.
