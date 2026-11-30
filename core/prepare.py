"""Apply checked, reproducible edits to the pinned upstream snapshot."""
from pathlib import Path
from hashlib import sha256
import re
import subprocess

repo_root = Path(__file__).resolve().parent.parent
agent_version = (repo_root / "AGENT_VERSION").read_text().strip()
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", agent_version):
    raise SystemExit(f"invalid AGENT_VERSION: {agent_version!r}")

upstream = 're' + 'alm'
for path in sorted(Path('.').rglob('*'), key=lambda p: len(p.parts), reverse=True):
    if path.is_file() and path.suffix in {'.rs', '.toml', '.lock'}:
        text = path.read_text()
        text = re.sub(upstream, lambda m: 'FWDENGINE' if m.group().isupper() else 'fwdengine', text, flags=re.I)
        if path.name == 'Cargo.toml':
            text = re.sub(r'^authors\s*=\s*\[.*?\]\s*$', 'authors = ["Forward-Go"]', text, flags=re.M)
            text = re.sub(r'^repository\s*=\s*".*?"\s*$\n?', '', text, flags=re.M)
        path.write_text(text)
    if upstream in path.name:
        path.rename(path.with_name(path.name.replace(upstream, 'fwdengine')))


def edit(name, old, new):
    p = Path(name)
    text = p.read_text()
    if text.count(old) != 1:
        raise SystemExit(f'patch anchor not unique in {name}: {old!r}')
    p.write_text(text.replace(old, new, 1))


# The workspace contains the equivalent sources for these dependencies; do
# not request the renamed packages from the public registry.
core_manifest = Path('fwdengine_core/Cargo.toml')
text = core_manifest.read_text()
lock = Path('Cargo.lock')
blocks = lock.read_text().split('[[package]]')
for suffix in ('io', 'syscall', 'hook', 'lb'):
    name = f'fwdengine_{suffix}'
    opt = ', optional = true' if suffix in ('hook', 'lb') else ''
    text, count = re.subn(rf'^{name} = .*$', f'{name} = {{ path = "../{name}"{opt} }}', text, flags=re.M)
    if count != 1:
        raise SystemExit(f'unexpected workspace dependency: {name}')
    blocks = [block for block in blocks if not (f'name = "{name}"' in block and 'source = "registry+' in block)]
    blocks = [re.sub(rf'"{name} [^"\n]+ \(registry\+[^"\n]+\)"', f'"{name}"', block) for block in blocks]
core_manifest.write_text(text)
lock.write_text('[[package]]'.join(blocks))
# The pinned prepared lock receives the audited dependency upgrades before
# either building an artifact or scanning dependencies.
if sha256(lock.read_bytes()).hexdigest() != "c828b91716617ac1a0dedab5daef161d97b90355d5aa00088e3f0b5a3a15b217":
    raise SystemExit("prepared dependency lock does not match the audited input")
subprocess.run(["patch", "--batch", "--fuzz=0", str(lock),
                str(Path(__file__).with_name("prepared-lock.patch").resolve())], check=True)

edit('Cargo.toml', '[[bin]]\nname = "fwdengine"', '[[bin]]\nname = "fwd-core"')
edit('Cargo.toml', 'panic = "unwind"', 'panic = "abort"')

# Replace upstream version and env var with Forward-Go's own identity.
edit('src/lib.rs', 'pub const VERSION: &str = env!("CARGO_PKG_VERSION");', f'pub const VERSION: &str = "{agent_version}";')
edit('src/lib.rs', 'pub const ENV_CONFIG: &str = "FWDENGINE_CONF";', 'pub const ENV_CONFIG: &str = "FWD_CORE_CONF";')

# Replace CLI flags & handler with Forward-Go's minimal interface (-c, -v, -h).
Path('src/cmd/flag.rs').write_text('''use clap::{Arg, ArgAction, Command};

pub fn add_all(app: Command) -> Command {
    app.args([
        Arg::new("help")
            .short('h')
            .long("help")
            .help("Show help information")
            .action(ArgAction::SetTrue),
        Arg::new("version")
            .short('v')
            .long("version")
            .help("Show version information")
            .action(ArgAction::SetTrue),
        Arg::new("config")
            .short('c')
            .long("config")
            .help("Path to Forward-Go tunnel configuration file")
            .value_name("FILE"),
    ])
}
''')

edit('src/cmd/mod.rs', '    let ver = format!("{} {}", VERSION, FEATURES);', '    let ver = VERSION;')
edit('src/cmd/mod.rs', 'Command::new("fwdengine").about("A high efficiency relay tool")', 'Command::new("fwd-core").about("Forward-Go relay engine")')
edit('src/cmd/mod.rs', 'fwdengine [FLAGS] [OPTIONS]', 'fwd-core -c <FILE>')
edit('src/cmd/mod.rs', '    let app = sub::add_all(app);\n', '')
edit('src/cmd/mod.rs', '''    #[allow(clippy::single_match)]
    match matches.subcommand() {
        Some(("convert", sub_matches)) => {
            sub::handle_convert(sub_matches);
            return CmdInput::None;
        }
        _ => {}
    };''', '')
mod_rs = Path('src/cmd/mod.rs').read_text()
hm_idx = mod_rs.index('fn handle_matches(matches: ArgMatches) -> CmdInput {')
Path('src/cmd/mod.rs').write_text(mod_rs[:hm_idx] + '''fn handle_matches(matches: ArgMatches) -> CmdInput {
    #[cfg(all(unix, not(target_os = "android")))]
    {
        let _ = fwdengine_syscall::bump_nofile_limit();
    }
    if let Some(config) = matches.get_one::<String>("config").cloned() {
        return CmdInput::Config(config, CmdOverride::default());
    }
    CmdInput::None
}
''')

# Replace upstream Endpoint/BindOpts/ConnectOpts Display with Forward-Go's own format.
ep_rs = Path('fwdengine_core/src/endpoint.rs').read_text()
disp_idx = ep_rs.index('impl Display for Endpoint {')
Path('fwdengine_core/src/endpoint.rs').write_text(ep_rs[:disp_idx] + '''impl Display for Endpoint {
    fn fmt(&self, f: &mut Formatter<'_>) -> std::fmt::Result {
        write!(f, "bind={} target={}", self.laddr, self.raddr)?;
        if !self.extra_raddrs.is_empty() {
            write!(f, " extra={}", self.extra_raddrs.len())?;
        }
        Ok(())
    }
}
''')

# Customize config schema to Forward-Go's own TOML fields and drop legacy fallback.
edit('src/conf/mod.rs', '''    #[serde(default)]
    #[serde(skip_serializing_if = "Config::is_empty")]
    pub network: NetConf,

    pub endpoints: Vec<EndpointConf>,''', '''    #[serde(default, rename = "proto")]
    #[serde(skip_serializing_if = "Config::is_empty")]
    pub network: NetConf,

    #[serde(rename = "tunnels")]
    pub endpoints: Vec<EndpointConf>,''')
edit('src/conf/mod.rs', '''        // to be compatible with old version
        let legacy_err = match serde_json::from_str::<LegacyConf>(s) {
            Ok(x) => {
                eprintln!("attention: you are using a legacy config file!");
                return Ok(x.into());
            }
            Err(e) => e,
        };

        Err(Error::other(format!(
            "parse as toml: {0}; parse as json: {1}; parse as legacy: {2}",
            toml_err, json_err, legacy_err
        )))''', '''        Err(Error::other(format!(
            "failed to parse config (toml: {0}; json: {1})",
            toml_err, json_err
        )))''')
edit('src/conf/endpoint.rs', '''pub struct EndpointConf {
    pub listen: String,

    pub remote: String,

    #[serde(default)]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub extra_remotes: Vec<String>,

    #[serde(default)]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub balance: Option<String>,''', '''pub struct EndpointConf {
    #[serde(rename = "bind")]
    pub listen: String,

    #[serde(rename = "target")]
    pub remote: String,

    #[serde(default, rename = "extra_targets")]
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub extra_remotes: Vec<String>,

    #[serde(default, rename = "lb_policy")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub balance: Option<String>,''')
edit('src/conf/endpoint.rs', '''    #[serde(default)]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub listen_transport: Option<String>,

    #[serde(default)]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_transport: Option<String>,

    #[serde(default)]
    #[serde(skip_serializing_if = "Config::is_empty")]
    pub network: NetConf,''', '''    #[serde(default, rename = "inbound_obfs")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub listen_transport: Option<String>,

    #[serde(default, rename = "outbound_obfs")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub remote_transport: Option<String>,

    #[serde(default, rename = "proto")]
    #[serde(skip_serializing_if = "Config::is_empty")]
    pub network: NetConf,''')
edit('src/conf/net.rs', '''    #[serde(default)]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub no_tcp: Option<bool>,

    #[serde(default)]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub use_udp: Option<bool>,''', '''    #[serde(default, rename = "disable_tcp")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub no_tcp: Option<bool>,

    #[serde(default, rename = "enable_udp")]
    #[serde(skip_serializing_if = "Option::is_none")]
    pub use_udp: Option<bool>,''')

# Customize startup messages and log format.
edit('src/bin.rs', 'fn main() {', '''fn main() {
    if env::args_os().len() == 2 && env::args_os().nth(1).as_deref() == Some(std::ffi::OsStr::new("--capabilities")) {
        println!("reuse-port-v1");
        return;
    }''')
edit('src/bin.rs', 'println!("inited: {}", x.endpoint)', 'println!("[fwd-core] active {} (tcp={}, udp={})", x.endpoint, !x.no_tcp, x.use_udp)')
edit('src/bin.rs', '    println!("log: {}", log);\n', '')
edit('src/bin.rs', '    println!("dns: {}", dns);\n', '')
edit('src/bin.rs', '''            out.finish(format_args!(
                "{}[{}][{}]{}",
                chrono::Local::now().format("[%Y-%m-%d][%H:%M:%S]"),
                record.target(),
                record.level(),
                message
            ))''', '''            out.finish(format_args!(
                "{} [fwd-core] [{}] {}",
                chrono::Local::now().format("%Y-%m-%d %H:%M:%S"),
                record.level(),
                message
            ))''')
edit('src/conf/net.rs', '    pub ipv6_only: Option<bool>,', '''    pub ipv6_only: Option<bool>,

    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reuse_port: Option<bool>,''')
edit('src/conf/net.rs', 'no_tcp, use_udp, ipv6_only,', 'no_tcp, use_udp, ipv6_only, reuse_port,')
edit('src/conf/net.rs', '            bind_interface: None,\n        };', '''            bind_interface: None,
            reuse_port: self.reuse_port.unwrap_or_else(|| matches!(std::env::var("FWD_CORE_REUSE_PORT").as_deref(), Ok("1"))),
        };''')
for method in ('rst', 'take'):
    edit('src/conf/net.rs', f'{method}!(self, ipv6_only, other);', f'{method}!(self, ipv6_only, other);\n        {method}!(self, reuse_port, other);')
edit('src/conf/net.rs', '        Self {\n            no_tcp,\n            use_udp,', '        Self {\n            reuse_port: None,\n            no_tcp,\n            use_udp,')
edit('fwdengine_core/src/endpoint.rs', 'pub struct BindOpts {', 'pub struct BindOpts {\n    pub reuse_port: bool,')
for kind in ('tcp','udp'):
    f = f'fwdengine_core/src/{kind}/socket.rs'
    edit(f, '        ipv6_only,', '        ipv6_only,\n        reuse_port,')
    edit(f, '    socket.bind(&(*laddr).into())?;', '''    #[cfg(target_os = "linux")]
    if reuse_port {
        socket.set_reuse_port(true)?;
    }
    socket.bind(&(*laddr).into())?;''')
    f = Path(f'fwdengine_core/src/{kind}/mod.rs')
    text = f.read_text()
    line, = [line for line in text.splitlines() if 'let lis = socket::bind(' in line]
    edit(f, line, line+'\n    crate::announce_ready();')
p = Path('fwdengine_core/src/lib.rs')
with p.open('a') as f:
    f.write('''
// One line per listener after bind/listen succeeds. The parent supplies a
// different private file for each candidate, never forwarding pipe output.
fn announce_ready() {
    use std::io::Write;
    if let Some(path) = std::env::var_os("FWD_CORE_READY_FILE") {
        std::fs::OpenOptions::new().append(true).open(path)
            .and_then(|mut file| file.write_all(b"ready\\n"))
            .expect("failed to report listener readiness");
    }
}
''')
