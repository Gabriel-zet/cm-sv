import { useState, type FormEvent } from "react";
import { LockKeyhole } from "lucide-react";

type LoginViewProps = {
  onLogin: (username: string, password: string) => Promise<void>;
};

export function LoginView({ onLogin }: LoginViewProps) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [isSubmitting, setIsSubmitting] = useState(false);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError(null);
    setIsSubmitting(true);

    try {
      await onLogin(username, password);
    } catch (loginError) {
      setError(
        loginError instanceof Error
          ? loginError.message
          : "Não foi possível entrar. Tente novamente.",
      );
    } finally {
      setIsSubmitting(false);
    }
  }

  return (
    <main className="login-screen">
      <section className="login-card" aria-labelledby="login-title">
        <div className="login-icon" aria-hidden="true">
          <LockKeyhole size={20} strokeWidth={1.7} />
        </div>
        <div className="login-heading">
          <p className="eyebrow">MONITORAMENTO PRIVADO</p>
          <h1 id="login-title">Acesse seu DVR</h1>
          <p>Entre com suas credenciais para continuar.</p>
        </div>

        <form className="login-form" onSubmit={handleSubmit}>
          <label htmlFor="login-username">Usuário</label>
          <input
            autoComplete="username"
            id="login-username"
            name="username"
            onChange={(event) => setUsername(event.target.value)}
            required
            value={username}
          />

          <label htmlFor="login-password">Senha</label>
          <input
            autoComplete="current-password"
            id="login-password"
            name="password"
            onChange={(event) => setPassword(event.target.value)}
            required
            type="password"
            value={password}
          />

          {error && (
            <p className="login-error" role="alert">
              {error}
            </p>
          )}

          <button className="login-submit" disabled={isSubmitting} type="submit">
            {isSubmitting ? "Entrando…" : "Entrar"}
          </button>
        </form>
      </section>
    </main>
  );
}
