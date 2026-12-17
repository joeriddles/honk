import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import NatsApp from "./NatsApp.tsx";
import "../style.css";
import "../pair/pair.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <NatsApp />
  </StrictMode>,
);
