# Transitlog Frontend

This is the Vite + React frontend for the Transitlog app.

## Prerequisites

- Node.js 18 or newer
- npm

## Install dependencies

From the repository root:

```bash
cd frontend
npm install
```

## Start the app in development mode

```bash
cd frontend
npm run dev
```

This starts the Vite development server. By default, the app is usually available at:

```text
http://localhost:5173
```

If you want to expose it on the network or avoid local host binding issues, run:

```bash
npm run dev -- --host 0.0.0.0
```

## Build for production

```bash
cd frontend
npm run build
```

This creates a production build in the `dist/` directory.

## Preview the production build

```bash
cd frontend
npm run preview -- --host 0.0.0.0
```

The preview server runs locally and serves the generated production bundle.

## Linting

```bash
cd frontend
npm run lint
```

## Notes

- The frontend is served by Vite and hot-reloads during development.
- If the default port is already in use, Vite will automatically choose the next available port and print the new URL in the terminal.
