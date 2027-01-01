import { Links, Meta, Outlet, Scripts } from "react-router";
export function Layout({ children }) {
  return (<html lang="en"><head><Meta /><Links /></head><body>{children}<Scripts /></body></html>);
}
export default function App() { return <Outlet />; }
export function HydrateFallback() { return <p>Loading</p>; }
