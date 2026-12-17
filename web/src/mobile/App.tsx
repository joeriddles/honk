// Older iOS does not match display-mode: standalone, so the page also reads navigator.standalone.
function installed(): boolean {
  const ios = (navigator as Navigator & { standalone?: boolean }).standalone;
  return window.matchMedia("(display-mode: standalone)").matches || ios === true;
}

export function App() {
  return (
    <main style={{ fontFamily: "system-ui, sans-serif", textAlign: "center", padding: "20vh 1rem" }}>
      <h1>🪿 honk</h1>
      <p>{installed() ? "Installed" : "Not installed. Add honk to your Home Screen."}</p>
    </main>
  );
}
