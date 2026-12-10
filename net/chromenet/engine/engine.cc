// Copyright 2026 Go Suda. MIT License.

#ifdef UNSAFE_BUFFERS_BUILD
#pragma allow_unsafe_buffers
#endif

#include <signal.h>
#include <string.h>

#include "build/build_config.h"
#if BUILDFLAG(IS_POSIX)
#include <pthread.h>
#endif

#include <map>
#include <string>
#include <string_view>
#include <utility>
#include <vector>

#include "base/at_exit.h"
#include "base/command_line.h"
#include "base/feature_list.h"
#include "base/functional/bind.h"
#include "base/functional/callback.h"
#include "base/i18n/icu_util.h"
#include "base/logging.h"
#include "base/no_destructor.h"
#include "base/strings/strcat.h"
#include "base/strings/string_split.h"
#include "base/strings/string_util.h"
#include "base/synchronization/lock.h"
#include "base/synchronization/waitable_event.h"
#include "base/task/thread_pool/thread_pool_instance.h"
#include "base/threading/thread.h"
#include "base/time/time.h"
#include "build/build_config.h"
#include "net/base/net_errors.h"
#include "net/base/network_delegate.h"
#include "net/base/request_priority.h"
#include "net/cert/cert_verifier.h"
#include "net/cert/cert_verify_result.h"
#include "net/cert/x509_certificate.h"
#include "net/cookies/cookie_store.h"
#include "net/http/http_network_session.h"
#include "net/http/http_util.h"
#include "net/proxy_resolution/proxy_config.h"
#include "net/proxy_resolution/proxy_config_service_fixed.h"
#include "net/proxy_resolution/proxy_config_with_annotation.h"
#include "net/quic/quic_context.h"
#include "net/traffic_annotation/network_traffic_annotation.h"
#include "net/url_request/url_request_context.h"
#include "net/url_request/url_request_context_builder.h"
#include "third_party/chromenet/chrome_net.h"
#include "third_party/chromenet/internal.h"

namespace chromenet {

namespace {

constexpr net::NetworkTrafficAnnotationTag kProxyAnnotation =
    net::DefineNetworkTrafficAnnotation("chromenet_proxy_config", R"(
      semantics {
        sender: "chromenet"
        description: "Proxy configuration supplied by the Go program."
        trigger: "Engine creation."
        data: "None."
        destination: OTHER
      }
      policy {
        cookies_allowed: NO
        setting: "Not applicable: the engine is a library."
        policy_exception_justification: "Not applicable: the engine is a library."
      })");

base::Thread* g_net_thread = nullptr;

// The User-Agent of desktop Chrome with this engine's major version, in the reduced form Chrome
// sends (https://www.chromium.org/updates/ua-reduction/).
std::string DefaultUserAgent(std::string_view platform) {
  std::string_view token;
  if (platform == "windows") {
    token = "Windows NT 10.0; Win64; x64";
  } else if (platform == "macos") {
    token = "Macintosh; Intel Mac OS X 10_15_7";
  } else if (platform == "linux") {
    token = "X11; Linux x86_64";
  } else {
#if BUILDFLAG(IS_WIN)
    token = "Windows NT 10.0; Win64; x64";
#elif BUILDFLAG(IS_MAC)
    token = "Macintosh; Intel Mac OS X 10_15_7";
#else
    token = "X11; Linux x86_64";
#endif
  }
  return base::StrCat({"Mozilla/5.0 (", token,
                       ") AppleWebKit/537.36 (KHTML, like Gecko) Chrome/", CHROMENET_CHROME_MAJOR,
                       ".0.0.0 Safari/537.36"});
}

// Accepts every server certificate. Used only when the Go caller sets InsecureSkipVerify.
class AcceptAllCertVerifier : public net::CertVerifier {
 public:
  int Verify(const RequestParams& params,
             net::CertVerifyResult* verify_result,
             net::CompletionOnceCallback callback,
             std::unique_ptr<Request>* out_req,
             const net::NetLogWithSource& net_log) override {
    verify_result->Reset();
    verify_result->verified_cert = params.certificate();
    // QUIC (HTTP/3 and WebTransport) refuses a chain that is not "issued by a known root" unless
    // the host is allow-listed; with verification off that must not be a reason to fail.
    verify_result->is_issued_by_known_root = true;
    return net::OK;
  }
  void Verify2QwacBinding(
      const std::string& binding,
      const std::string& hostname,
      const scoped_refptr<net::X509Certificate>& tls_cert,
      base::OnceCallback<void(const scoped_refptr<net::X509Certificate>&)> callback,
      const net::NetLogWithSource& net_log) override {
    std::move(callback).Run(nullptr);
  }
  void SetConfig(const Config& config) override {}
  void AddObserver(Observer* observer) override {}
  void RemoveObserver(Observer* observer) override {}
};

bool ParseBool(std::string_view v, bool* out) {
  if (v == "1" || v == "true") {
    *out = true;
    return true;
  }
  if (v == "0" || v == "false") {
    *out = false;
    return true;
  }
  return false;
}

// Engines with identical options share one SharedContext, so connection pools, HTTP/2 sessions,
// QUIC sessions, and the host cache are reused across HQQ sessions and sequential requests.
// Idle contexts (engines == 0) stay alive for kIdleContextTTL (capped at kMaxIdleContexts LRU)
// so sequential requests don't lose TCP/TLS/H2/QUIC pools or DNS entries when concurrency hits 0.
constexpr base::TimeDelta kIdleContextTTL = base::Seconds(90);
constexpr size_t kMaxIdleContexts = 32;

struct Registry {
  base::Lock lock;
  struct Entry {
    scoped_refptr<SharedContext> shared;
    int engines = 0;
    uint64_t generation = 0;
    base::TimeTicks idle_since;
  };
  std::map<EngineConfig, Entry> entries;
};

Registry& GetRegistry() {
  static base::NoDestructor<Registry> registry;
  return *registry;
}

void EvictIdleContext(EngineConfig key, uint64_t generation) {
  Registry& registry = GetRegistry();
  scoped_refptr<SharedContext> dropped;
  {
    base::AutoLock hold(registry.lock);
    auto it = registry.entries.find(key);
    if (it != registry.entries.end() && it->second.engines == 0 &&
        it->second.generation == generation) {
      dropped = std::move(it->second.shared);
      registry.entries.erase(it);
    }
  }
}

struct RequestRegistry {
  base::Lock lock;
  uint64_t next_id = 1;
  std::map<uint64_t, scoped_refptr<Job>> jobs;
};

RequestRegistry& GetRequestRegistry() {
  static base::NoDestructor<RequestRegistry> registry;
  return *registry;
}

scoped_refptr<Job> FindJob(uint64_t id) {
  if (id == 0) {
    return nullptr;
  }
  RequestRegistry& registry = GetRequestRegistry();
  base::AutoLock hold(registry.lock);
  auto it = registry.jobs.find(id);
  return it != registry.jobs.end() ? it->second : nullptr;
}

}  // namespace

scoped_refptr<base::SingleThreadTaskRunner> NetRunner() {
  return g_net_thread->task_runner();
}

bool ParseEngineConfig(const char* data, size_t len, EngineConfig* out) {
  if (len > 0 && data == nullptr) {
    return false;
  }
  std::string platform;
  if (len > 0) {
    for (std::string_view line : base::SplitStringPiece(std::string_view(data, len), "\n",
                                                        base::KEEP_WHITESPACE,
                                                        base::SPLIT_WANT_NONEMPTY)) {
      if (!line.empty() && line.back() == '\r') {
        line.remove_suffix(1);
      }
      size_t eq = line.find('=');
      if (eq == std::string_view::npos) {
        return false;
      }
      std::string_view key = line.substr(0, eq);
      std::string_view value = line.substr(eq + 1);
      if (key == "user_agent") {
        if (!net::HttpUtil::IsValidHeaderValue(value)) {
          return false;
        }
        out->user_agent = std::string(value);
      } else if (key == "platform") {
        if (!value.empty() && value != "windows" && value != "macos" && value != "linux") {
          return false;
        }
        platform = std::string(value);
      } else if (key == "accept_language") {
        if (!net::HttpUtil::IsValidHeaderValue(value)) {
          return false;
        }
        out->accept_language = std::string(value);
      } else if (key == "proxy") {
        for (char ch : value) {
          unsigned char c = static_cast<unsigned char>(ch);
          if (c < 0x20 || c == 0x7f) {
            return false;
          }
        }
        out->proxy = std::string(value);
      } else if (key == "quic") {
        if (!ParseBool(value, &out->quic)) {
          return false;
        }
      } else if (key == "http2") {
        if (!ParseBool(value, &out->http2)) {
          return false;
        }
      } else if (key == "force_quic") {
        if (!ParseBool(value, &out->force_quic)) {
          return false;
        }
      } else if (key == "insecure_skip_verify") {
        if (!ParseBool(value, &out->insecure_skip_verify)) {
          return false;
        }
      } else {
        return false;
      }
    }
  }
  if (out->user_agent.empty()) {
    out->user_agent = DefaultUserAgent(platform);
  }
  if (out->accept_language.empty()) {
    out->accept_language = "en-US,en;q=0.9";
  }
  return true;
}

SharedContext::SharedContext(EngineConfig config)
    : base::RefCountedDeleteOnSequence<SharedContext>(NetRunner()), config_(std::move(config)) {}

SharedContext::~SharedContext() = default;

net::URLRequestContext* SharedContext::context() {
  if (context_) {
    return context_.get();
  }
  net::URLRequestContextBuilder builder;
  builder.set_user_agent(config_.user_agent);
  builder.set_accept_language(config_.accept_language);
  builder.set_network_delegate(CreateHeaderOrderNetworkDelegate());
  net::ProxyConfig proxy = net::ProxyConfig::CreateDirect();
  if (!config_.proxy.empty()) {
    proxy.proxy_rules().ParseFromString(config_.proxy);
  }
  builder.set_proxy_config_service(std::make_unique<net::ProxyConfigServiceFixed>(
      net::ProxyConfigWithAnnotation(proxy, kProxyAnnotation)));
  builder.DisableHttpCache();
  builder.SetCookieStore(nullptr);  // the Go caller owns cookies (http.Client.Jar)
  builder.set_enable_brotli(true);
  builder.set_enable_zstd(true);
  net::HttpNetworkSessionParams session_params;
  session_params.enable_http2 = config_.http2;
  session_params.enable_quic = config_.quic;
  builder.set_http_network_session_params(session_params);
  auto quic = std::make_unique<net::QuicContext>();
  quic->params()->force_quic_everywhere = config_.force_quic;
  builder.set_quic_context(std::move(quic));
  if (config_.insecure_skip_verify) {
    builder.SetCertVerifier(std::make_unique<AcceptAllCertVerifier>());
  }
  context_ = builder.Build();
  return context_.get();
}

}  // namespace chromenet

// C API --------------------------------------------------------------------------------------

struct chrome_request {
  scoped_refptr<chromenet::RequestCore> core;
  scoped_refptr<chromenet::Job> job;
  uint64_t id = 0;
};

extern "C" {

int chrome_net_init(int argc, char** argv) {
#if BUILDFLAG(IS_POSIX)
  signal(SIGPIPE, SIG_IGN);
  // hqqrpc_main takes SIGINT and SIGTERM on one thread with sigwait(), and wakes that thread at
  // shutdown with kill(getpid(), SIGTERM). Block both before Chromium starts its threads, which
  // inherit the mask, so the signal never reaches a thread with the default action.
  sigset_t shutdown_signals;
  sigemptyset(&shutdown_signals);
  sigaddset(&shutdown_signals, SIGINT);
  sigaddset(&shutdown_signals, SIGTERM);
  if (pthread_sigmask(SIG_BLOCK, &shutdown_signals, nullptr) != 0) {
    return 1;
  }
#endif
  static base::AtExitManager* at_exit = new base::AtExitManager();
  (void)at_exit;
  base::CommandLine::Init(argc, argv);
  logging::SetMinLogLevel(logging::LOGGING_ERROR);
  if (!base::i18n::InitializeICU()) {
    return 1;
  }
  base::FeatureList::InitInstance(std::string(), std::string());
  base::ThreadPoolInstance::CreateAndStartWithDefaultParams("chromenet");
  chromenet::g_net_thread = new base::Thread("chromenet-network");
  if (!chromenet::g_net_thread->StartWithOptions(
          base::Thread::Options(base::MessagePumpType::IO, 0))) {
    return 1;
  }
  return 0;
}

chrome_engine_t* chrome_engine_create(const void* opts, size_t opts_len) {
  chromenet::EngineConfig config;
  if (!chromenet::ParseEngineConfig(static_cast<const char*>(opts), opts_len, &config)) {
    return nullptr;
  }
  scoped_refptr<chromenet::SharedContext> shared;
  {
    chromenet::Registry& registry = chromenet::GetRegistry();
    base::AutoLock hold(registry.lock);
    chromenet::Registry::Entry& entry = registry.entries[config];
    if (!entry.shared) {
      entry.shared = base::MakeRefCounted<chromenet::SharedContext>(config);
    }
    entry.engines++;
    entry.generation++;
    entry.idle_since = base::TimeTicks();
    shared = entry.shared;
  }
  return new chrome_engine{std::move(config), std::move(shared)};
}

int32_t chrome_engine_destroy(chrome_engine_t* e) {
  std::vector<scoped_refptr<chromenet::SharedContext>> evicted;
  bool schedule_evict = false;
  chromenet::EngineConfig key = std::move(e->key);
  uint64_t gen = 0;
  {
    chromenet::Registry& registry = chromenet::GetRegistry();
    base::AutoLock hold(registry.lock);
    auto it = registry.entries.find(key);
    if (it != registry.entries.end() && --it->second.engines == 0) {
      gen = ++it->second.generation;
      it->second.idle_since = base::TimeTicks::Now();
      schedule_evict = true;
      size_t idle_count = 0;
      for (const auto& [k, ent] : registry.entries) {
        if (ent.engines == 0) {
          idle_count++;
        }
      }
      while (idle_count > chromenet::kMaxIdleContexts) {
        auto oldest = registry.entries.end();
        for (auto iter = registry.entries.begin(); iter != registry.entries.end(); ++iter) {
          if (iter->second.engines == 0 &&
              (oldest == registry.entries.end() ||
               iter->second.idle_since < oldest->second.idle_since)) {
            oldest = iter;
          }
        }
        if (oldest == registry.entries.end()) {
          break;
        }
        if (oldest->first == key) {
          schedule_evict = false;
        }
        evicted.push_back(std::move(oldest->second.shared));
        registry.entries.erase(oldest);
        idle_count--;
      }
    }
  }
  delete e;
  evicted.clear();
  if (schedule_evict) {
    chromenet::NetRunner()->PostDelayedTask(
        FROM_HERE, base::BindOnce(&chromenet::EvictIdleContext, std::move(key), gen),
        chromenet::kIdleContextTTL);
  }
  return CHROME_NET_OK;
}

chrome_request_t* chrome_request_start(chrome_engine_t* e,
                                       const void* head,
                                       size_t head_len,
                                       int64_t body_len,
                                       uint32_t flags,
                                       const void* init_body,
                                       size_t init_body_len,
                                       uint64_t* id) {
  *id = 0;
  constexpr uint32_t kValidReqFlags = CHROME_REQ_CAN_REWIND | CHROME_REQ_BODY_COMPLETE |
                                      CHROME_REQ_HEADER_ORDER | CHROME_REQ_PRIORITY_MASK;
  const bool can_rewind = (flags & CHROME_REQ_CAN_REWIND) != 0;
  const bool body_complete = (flags & CHROME_REQ_BODY_COMPLETE) != 0;
  auto core = base::MakeRefCounted<chromenet::RequestCore>();
  auto job = base::MakeRefCounted<chromenet::Job>(e->shared, core, can_rewind);
  auto* r = new chrome_request{core, job, 0};
  const uint32_t prio_code = (flags & CHROME_REQ_PRIORITY_MASK) >> CHROME_REQ_PRIORITY_SHIFT;
  net::RequestPriority priority = net::DEFAULT_PRIORITY;
  switch (prio_code) {
    case 0:
      priority = net::DEFAULT_PRIORITY;
      break;
    case 1:
      priority = net::THROTTLED;
      break;
    case 2:
      priority = net::IDLE;
      break;
    case 3:
      priority = net::LOWEST;
      break;
    case 4:
      priority = net::LOW;
      break;
    case 5:
      priority = net::MEDIUM;
      break;
    case 6:
      priority = net::HIGHEST;
      break;
    default:
      core->Finish(net::ERR_INVALID_ARGUMENT);
      return r;
  }
  chromenet::RequestParams params;
  if ((flags & ~kValidReqFlags) != 0 || body_len < -1 ||
      (body_complete && (body_len < 0 || static_cast<uint64_t>(body_len) != init_body_len)) ||
      (!body_complete && init_body_len != 0) ||
      !chromenet::ParseRequestHead(static_cast<const char*>(head), head_len, flags, &params)) {
    core->Finish(net::ERR_INVALID_ARGUMENT);
    return r;
  }
  params.priority = priority;
  params.body_len = body_len;
  params.can_rewind = can_rewind;
  params.body_complete = body_complete;
  if (init_body_len > 0 && init_body != nullptr) {
    params.initial_body.assign(static_cast<const char*>(init_body), init_body_len);
  }
  if (body_len != 0 && !body_complete) {
    chromenet::RequestRegistry& reg = chromenet::GetRequestRegistry();
    base::AutoLock hold(reg.lock);
    uint64_t req_id = reg.next_id++;
    reg.jobs[req_id] = job;
    r->id = req_id;
    *id = req_id;
  }
  chromenet::NetRunner()->PostTask(
      FROM_HERE, base::BindOnce(&chromenet::Job::Start, job, std::move(params)));
  return r;
}

int32_t chrome_request_write(uint64_t id,
                             uint32_t epoch,
                             uint32_t flags,
                             const void* data,
                             size_t data_len) {
  scoped_refptr<chromenet::Job> job = chromenet::FindJob(id);
  if (!job) {
    return net::ERR_ABORTED;
  }
  if ((flags & CHROME_WRITE_ABORT) != 0) {
    job->core()->Finish(net::ERR_ABORTED);
    chromenet::NetRunner()->PostTask(FROM_HERE, base::BindOnce(&chromenet::Job::Cancel, job));
    return net::ERR_ABORTED;
  }
  base::AutoLock write_hold(job->core()->write_lock());
  int pre = job->core()->BeginWrite(epoch);
  if (pre != net::OK) {
    return pre;
  }
  bool eof = (flags & CHROME_WRITE_EOF) != 0;
  std::string chunk;
  if (data_len > 0 && data != nullptr) {
    chunk.assign(static_cast<const char*>(data), data_len);
  }
  chromenet::NetRunner()->PostTask(
      FROM_HERE, base::BindOnce(&chromenet::Job::Write, job, epoch, std::move(chunk), eof));
  return job->core()->WaitWrite(epoch, /*wait_for_head=*/eof && job->can_rewind());
}

int32_t chrome_request_wait(chrome_request_t* r, void* head, size_t head_cap, size_t* head_len) {
  std::string h;
  int rv = r->core->WaitHead(&h);
  if (rv != net::OK) {
    *head_len = 0;
    return rv;
  }
  if (h.size() > head_cap) {
    *head_len = 0;
    return net::ERR_RESPONSE_HEADERS_TOO_BIG;
  }
  memcpy(head, h.data(), h.size());
  *head_len = h.size();
  return net::OK;
}

size_t chrome_request_read(chrome_request_t* r,
                           void* buf,
                           size_t buf_cap,
                           bool* eof,
                           int32_t* net_error) {
  if (buf_cap == 0) {
    *eof = false;
    *net_error = net::OK;
    return 0;
  }
  r->core->BeginRead();
  chromenet::NetRunner()->PostTask(FROM_HERE,
                                   base::BindOnce(&chromenet::Job::Read, r->job, buf_cap));
  int err = net::OK;
  size_t n = r->core->WaitRead(static_cast<char*>(buf), buf_cap, eof, &err);
  *net_error = err;
  return n;
}

void chrome_request_cancel(chrome_request_t* r) {
  r->core->Finish(net::ERR_ABORTED);
  chromenet::NetRunner()->PostTask(FROM_HERE, base::BindOnce(&chromenet::Job::Cancel, r->job));
}

const char* chrome_net_error_name(int32_t error) {
  thread_local std::string name;
  name = net::ErrorToShortString(error);
  if (name.starts_with("net::")) {
    name.erase(0, 5);
  }
  return name.c_str();
}

const char* chrome_net_version(void) {
  return CHROMENET_CHROME_VERSION;
}

int32_t chrome_request_destroy(chrome_request_t* r) {
  if (r->id != 0) {
    chromenet::RequestRegistry& reg = chromenet::GetRequestRegistry();
    base::AutoLock hold(reg.lock);
    reg.jobs.erase(r->id);
  }
  r->core->Finish(net::ERR_ABORTED);
  chromenet::NetRunner()->PostTask(FROM_HERE, base::BindOnce(&chromenet::Job::Cancel, r->job));
  delete r;
  return CHROME_NET_OK;
}

}  // extern "C"
