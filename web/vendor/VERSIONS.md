# Vendored browser libraries

Vendored so the UI works offline.

| File | Package | Version | License |
|------|---------|---------|---------|
| galaxy3d.bundle.js | 3d-force-graph 1.80.3 + three 0.187.0, exposed as `window.Galaxy3D = { ForceGraph3D, THREE }` (built by `tools/vendor/build.sh`) | see left | MIT |
| force-graph.min.js | force-graph | 1.52.1 | MIT |
| marked.umd.js | marked | 18.3.0 | MIT |
| purify.min.js | dompurify | 3.5.0 | Apache-2.0 / MPL-2.0 |

force-graph, marked and DOMPurify are unmodified downloads from cdn.jsdelivr.net.
