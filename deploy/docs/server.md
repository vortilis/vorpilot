# VorPilot Server Standard and Pro

Server Standard and Pro are the editions of VorPilot Server for teams. They are
built on the code of this repository and add:

- **per-user identity**: every signed-in user works on the clusters as
  themselves, with their own groups, so Kubernetes RBAC and the audit log see
  the person;
- **agents** that connect clusters the hub cannot reach directly, with port
  forwarding through them;
- **kubectl through the hub**, with the same identity and permissions as the UI;
- an **Admins area** for the hub's settings and its users.

They are licensed separately and installed with their own chart. The
installation guide will be published here together with the editions'
release. Until then, see [vortilis.com](https://vortilis.com).

To compare with Server CE, which you can install from this repository, see
[server-ce.md](server-ce.md).
